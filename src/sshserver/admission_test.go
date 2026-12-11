package sshserver

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

func TestAdmissionLimitsConnectionsSessionsAndRegistrations(t *testing.T) {
	controller := newAdmissionController(AdmissionConfig{
		MaxConnections: 2, MaxConnectionsPerIP: 1, MaxSessions: 1,
		HandshakesPerMinute: 10, RegistrationsPerHour: 1,
	})
	if !controller.acquireConnection("192.0.2.1") {
		t.Fatal("first connection rejected")
	}
	if controller.acquireConnection("192.0.2.1") {
		t.Fatal("per-IP connection limit was not enforced")
	}
	if !controller.acquireConnection("192.0.2.2") {
		t.Fatal("second IP connection rejected")
	}
	if controller.acquireConnection("192.0.2.3") {
		t.Fatal("global connection limit was not enforced")
	}
	controller.releaseConnection("192.0.2.1")
	if !controller.acquireConnection("192.0.2.3") {
		t.Fatal("released connection capacity was not reusable")
	}

	if !controller.acquireSession() || controller.acquireSession() {
		t.Fatal("session limit was not enforced")
	}
	controller.releaseSession()
	if !controller.acquireSession() {
		t.Fatal("released session capacity was not reusable")
	}

	if !controller.AllowRegistration("192.0.2.4") ||
		controller.AllowRegistration("192.0.2.4") {
		t.Fatal("registration limit was not enforced")
	}
	metrics := controller.metrics()
	if metrics.ConnectionsActive != 2 || metrics.ConnectionsRejected != 2 ||
		metrics.SessionsRejected != 1 || metrics.RegistrationsRejected != 1 {
		t.Fatalf("unexpected admission metrics: %#v", metrics)
	}
}

func TestIPLimitersKeepLiveQuotasAtCapacity(t *testing.T) {
	for _, window := range []time.Duration{time.Minute, time.Hour} {
		t.Run(window.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newAdmissionController(AdmissionConfig{MaxConnections: 1, MaxConnectionsPerIP: 1,
					HandshakesPerMinute: 2, RegistrationsPerHour: 2})
				allow := a.AllowRegistration
				if window == time.Minute {
					allow = func(ip string) bool {
						if !a.acquireConnection(ip) {
							return false
						}
						a.releaseConnection(ip)
						return true
					}
				}
				if !allow("oldest") {
					t.Fatal("first IP rejected")
				}
				time.Sleep(time.Second)
				for i := 1; i < maxRateLimitIPs; i++ {
					if !allow(strconv.Itoa(i)) {
						t.Fatalf("IP %d rejected before capacity", i)
					}
				}
				time.Sleep(window - time.Second - time.Nanosecond)
				if allow("new") || !allow("oldest") || allow("oldest") {
					t.Fatal("full table did not preserve the oldest IP's remaining quota")
				}
				time.Sleep(time.Nanosecond)
				if !allow("new") || allow("another") {
					t.Fatal("expected exactly one reusable slot at the first window boundary")
				}
				time.Sleep(time.Second)
				if !allow("oldest") || !allow("another") || !allow("new") || allow("new") {
					t.Fatal("expiring the remaining windows disturbed the new IP's quota")
				}
			})
		})
	}
}
