package sshserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"charm.land/ssh"
	gossh "golang.org/x/crypto/ssh"

	"sshrpg/src/ui"
)

type identityKey struct{}

type Server struct {
	server    *ssh.Server
	log       *slog.Logger
	admission *admissionController
}

func New(
	addr, hostKeyPath string,
	runner *ui.Runner,
	log *slog.Logger,
	admissionConfig AdmissionConfig,
) (*Server, error) {
	signer, err := loadOrCreateHostKey(hostKeyPath)
	if err != nil {
		return nil, fmt.Errorf("host key: %w", err)
	}

	admission := newAdmissionController(admissionConfig)
	runner.SetRegistrationLimiter(admission)
	s := &ssh.Server{
		HandshakeTimeout: 15 * time.Second,
		Addr:             addr,
		IdleTimeout:      5 * time.Minute,
		MaxTimeout:       12 * time.Hour,
		Version:          "SSH-RPG",
		PublicKeyHandler: func(ctx ssh.Context, key ssh.PublicKey) bool {
			identity := ui.Identity{
				Fingerprint: gossh.FingerprintSHA256(key),
				KeyType:     key.Type(),
				PublicKey:   base64.StdEncoding.EncodeToString(key.Marshal()),
			}
			ctx.SetValue(identityKey{}, identity)
			return true
		},
		ConnCallback: func(_ ssh.Context, connection net.Conn) net.Conn {
			ip := remoteIP(connection.RemoteAddr())
			if !admission.acquireConnection(ip, time.Now()) {
				metrics := admission.metrics()
				log.Warn("SSH connection rejected", "remote_ip", ip,
					"connections_active", metrics.ConnectionsActive,
					"connections_rejected", metrics.ConnectionsRejected,
					"handshakes_rejected", metrics.HandshakesRejected)
				return nil
			}
			// Track the raw transport from acceptance, including handshakes that
			// the SSH library has not yet added to its authenticated connections.
			stopClose := context.AfterFunc(admission.lifetime, func() { _ = connection.Close() })
			return &admittedConn{Conn: connection, release: func() {
				stopClose()
				admission.releaseConnection(ip)
			}}
		},
		ChannelHandlers: map[string]ssh.ChannelHandler{"session": admission.handleSessionChannel},
		Handler: channelGame(func(session ssh.Session) {
			value := session.Context().Value(identityKey{})
			identity, ok := value.(ui.Identity)
			if !ok {
				_, _ = session.Write([]byte("Public-key authentication is required.\n"))
				return
			}
			runner.Run(session, identity)
			_, _ = session.Write([]byte("\x1b[?25h\x1b[?1049l"))
		}),
		LocalPortForwardingCallback:   func(_ ssh.Context, _ string, _ uint32) bool { return false },
		ReversePortForwardingCallback: func(_ ssh.Context, _ string, _ uint32) bool { return false },
	}
	s.AddHostKey(signer)
	return &Server{server: s, log: log, admission: admission}, nil
}

// SSH's default game handler runs asynchronously and its context normally lasts
// for the whole connection. Give each admitted channel its own cancellation.
type sessionContext struct {
	ssh.Context
	lifetime context.Context
	game     sync.Once
}

func (c *sessionContext) Done() <-chan struct{} { return c.lifetime.Done() }
func (c *sessionContext) Err() error            { return c.lifetime.Err() }
func (c *sessionContext) Value(key any) any     { return c.lifetime.Value(key) }

func channelGame(run ssh.Handler) ssh.Handler {
	return func(session ssh.Session) {
		ctx := session.Context().(*sessionContext)
		ctx.game.Do(func() { run(session) })
	}
}

func (a *admissionController) handleSessionChannel(s *ssh.Server, conn *gossh.ServerConn, ch gossh.NewChannel, parent ssh.Context) {
	if !a.acquireSession() {
		_ = ch.Reject(gossh.ResourceShortage, "The server is at its session limit. Please try again later.")
		return
	}
	defer a.releaseSession()
	lifetime, cancel := context.WithCancel(parent)
	ctx := &sessionContext{Context: parent, lifetime: lifetime}
	defer func() {
		cancel()
		// Wait for an active game to finish, or prevent a scheduled game
		// from starting after this channel has returned its slot.
		ctx.game.Do(func() {})
	}()
	ssh.DefaultSessionHandler(s, conn, ch, ctx)
}

const sessionDrainTimeout = 5 * time.Second

func (s *Server) ListenAndServe(ctx context.Context) error {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", s.server.Addr)
	if err != nil {
		return err
	}
	s.log.Info("SSH RPG listening", "addr", listener.Addr())
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	err = s.server.Serve(listener)
	if ctx.Err() != nil && errors.Is(err, net.ErrClosed) {
		err = nil
	}
	s.log.Info("SSH listener stopped; disconnecting players")
	return errors.Join(err, s.disconnectSessions())
}

func (s *Server) disconnectSessions() error {
	drained := s.admission.stop()
	timer := time.NewTimer(sessionDrainTimeout)
	defer timer.Stop()
	select {
	case <-drained:
		return nil
	case <-timer.C:
		return fmt.Errorf("SSH session cleanup exceeded %s", sessionDrainTimeout)
	}
}

func (s *Server) Metrics() AdmissionMetrics { return s.admission.metrics() }

func loadOrCreateHostKey(path string) (gossh.Signer, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return gossh.ParsePrivateKey(data)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return nil, err
	}
	data = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})
	if err := os.WriteFile(path, data, 0600); err != nil {
		return nil, err
	}
	return gossh.NewSignerFromKey(privateKey)
}
