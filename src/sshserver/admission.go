package sshserver

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type AdmissionConfig struct {
	MaxConnections       int
	MaxConnectionsPerIP  int
	MaxSessions          int
	HandshakesPerMinute  int
	RegistrationsPerHour int
}

type AdmissionMetrics struct {
	ConnectionsActive     int64
	ConnectionsAccepted   uint64
	ConnectionsRejected   uint64
	HandshakesRejected    uint64
	SessionsActive        int64
	SessionsAccepted      uint64
	SessionsRejected      uint64
	RegistrationsAllowed  uint64
	RegistrationsRejected uint64
}

// Each limiter has its own budget. At capacity, reject unseen IPs rather
// than evicting a live window and giving its owner a fresh quota.
const maxRateLimitIPs = 1024

type fixedWindowEntry struct {
	key     string
	expires time.Time
	count   int
	next    *fixedWindowEntry
}

type fixedWindowLimiter struct {
	mu      sync.Mutex
	window  time.Duration
	limit   int
	entries map[string]*fixedWindowEntry
	oldest  *fixedWindowEntry
	newest  *fixedWindowEntry
}

func newFixedWindowLimiter(window time.Duration, limit int) fixedWindowLimiter {
	return fixedWindowLimiter{window: window, limit: limit, entries: make(map[string]*fixedWindowEntry)}
}

func (l *fixedWindowLimiter) allow(key string) bool {
	if l.limit <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// Sample time under the lock so even concurrent arrivals append in
	// expiry order. Each window is visited once for removal, never refreshed
	// by hits or rejections.
	now := time.Now()
	for l.oldest != nil && !now.Before(l.oldest.expires) {
		delete(l.entries, l.oldest.key)
		l.oldest = l.oldest.next
	}
	if l.oldest == nil {
		l.newest = nil
	}
	if entry := l.entries[key]; entry != nil {
		if entry.count >= l.limit {
			return false
		}
		entry.count++
		return true
	}
	if len(l.entries) >= maxRateLimitIPs {
		return false
	}
	entry := &fixedWindowEntry{key: key, expires: now.Add(l.window), count: 1}
	l.entries[key] = entry
	if l.newest == nil {
		l.oldest = entry
	} else {
		l.newest.next = entry
	}
	l.newest = entry
	return true
}

type admissionController struct {
	config          AdmissionConfig
	mu              sync.Mutex
	connectionsByIP map[string]int
	connections     int
	sessions        int
	lifetime        context.Context
	disconnect      context.CancelFunc
	drained         chan struct{} // non-nil once admission is closed
	handshakes      fixedWindowLimiter
	registrations   fixedWindowLimiter

	connectionsActive     atomic.Int64
	connectionsAccepted   atomic.Uint64
	connectionsRejected   atomic.Uint64
	handshakesRejected    atomic.Uint64
	sessionsActive        atomic.Int64
	sessionsAccepted      atomic.Uint64
	sessionsRejected      atomic.Uint64
	registrationsAllowed  atomic.Uint64
	registrationsRejected atomic.Uint64
}

func newAdmissionController(config AdmissionConfig) *admissionController {
	lifetime, disconnect := context.WithCancel(context.Background())
	return &admissionController{
		config: config, connectionsByIP: make(map[string]int),
		lifetime: lifetime, disconnect: disconnect,
		handshakes:    newFixedWindowLimiter(time.Minute, config.HandshakesPerMinute),
		registrations: newFixedWindowLimiter(time.Hour, config.RegistrationsPerHour),
	}
}

func (a *admissionController) acquireConnection(ip string) bool {
	if !a.handshakes.allow(ip) {
		a.handshakesRejected.Add(1)
		a.connectionsRejected.Add(1)
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.drained != nil || a.connections >= a.config.MaxConnections ||
		a.connectionsByIP[ip] >= a.config.MaxConnectionsPerIP {
		a.connectionsRejected.Add(1)
		return false
	}
	a.connections++
	a.connectionsByIP[ip]++
	a.connectionsActive.Add(1)
	a.connectionsAccepted.Add(1)
	return true
}

func (a *admissionController) releaseConnection(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.connectionsByIP[ip] == 0 {
		return
	}
	a.connections--
	a.connectionsByIP[ip]--
	if a.connectionsByIP[ip] == 0 {
		delete(a.connectionsByIP, ip)
	}
	a.connectionsActive.Add(-1)
}

func (a *admissionController) acquireSession() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.drained != nil || a.sessions >= a.config.MaxSessions {
		a.sessionsRejected.Add(1)
		return false
	}
	a.sessions++
	a.sessionsActive.Add(1)
	a.sessionsAccepted.Add(1)
	return true
}

// Stop admitting channels before disconnecting transports. A session slot
// is released only after its runner has finished tearing down the game.
func (a *admissionController) stop() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.drained == nil {
		a.drained = make(chan struct{})
		a.disconnect()
		if a.sessions == 0 {
			close(a.drained)
		}
	}
	return a.drained
}

func (a *admissionController) releaseSession() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions == 0 {
		return
	}
	a.sessions--
	a.sessionsActive.Add(-1)
	if a.drained != nil && a.sessions == 0 {
		close(a.drained)
	}
}

func (a *admissionController) AllowRegistration(ip string) bool {
	if a.registrations.allow(ip) {
		a.registrationsAllowed.Add(1)
		return true
	}
	a.registrationsRejected.Add(1)
	return false
}

func (a *admissionController) metrics() AdmissionMetrics {
	return AdmissionMetrics{
		ConnectionsActive: a.connectionsActive.Load(), ConnectionsAccepted: a.connectionsAccepted.Load(),
		ConnectionsRejected: a.connectionsRejected.Load(), HandshakesRejected: a.handshakesRejected.Load(),
		SessionsActive: a.sessionsActive.Load(), SessionsAccepted: a.sessionsAccepted.Load(),
		SessionsRejected: a.sessionsRejected.Load(), RegistrationsAllowed: a.registrationsAllowed.Load(),
		RegistrationsRejected: a.registrationsRejected.Load(),
	}
}

type admittedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *admittedConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}

func remoteIP(address net.Addr) string {
	if address == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(address.String())
	if err == nil {
		return host
	}
	return address.String()
}
