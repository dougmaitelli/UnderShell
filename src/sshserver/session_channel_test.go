package sshserver

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/ssh"
	gossh "golang.org/x/crypto/ssh"

	"sshrpg/src/ui"
)

func singleSessionServer(t *testing.T) *Server {
	t.Helper()
	s, err := New("", filepath.Join(t.TempDir(), "host_key"), new(ui.Runner), slog.Default(), AdmissionConfig{
		MaxConnections: 1, MaxConnectionsPerIP: 1, MaxSessions: 1, HandshakesPerMinute: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func cleanupTransport(t *testing.T, transport io.Closer) {
	t.Helper()
	t.Cleanup(func() {
		if err := transport.Close(); err != nil {
			t.Errorf("close test transport: %v", err)
		}
	})
}

func TestHandshakeDeadlineReturnsConnectionCapacity(t *testing.T) {
	s := singleSessionServer(t)
	synctest.Test(t, func(t *testing.T) {
		local, peer := net.Pipe()
		cleanupTransport(t, peer)
		start := time.Now()
		go s.server.HandleConn(local)
		// Read the greeting without completing authentication.
		greeting, err := io.ReadAll(peer)
		synctest.Wait()
		if err != nil || !strings.HasPrefix(string(greeting), "SSH-2.0-") {
			t.Fatalf("handshake greeting: %q, %v", greeting, err)
		}
		if elapsed := time.Since(start); elapsed != 15*time.Second {
			t.Fatalf("incomplete handshake closed after %s", elapsed)
		}
		if m := s.Metrics(); m.ConnectionsAccepted != 1 || m.ConnectionsActive != 0 || m.SessionsAccepted != 0 {
			t.Fatalf("handshake teardown: %+v", m)
		}
	})
}

// Buffer both directions so SSH peers can exchange greetings concurrently on
// net.Pipe, while keeping all transport I/O on the test's virtual clock.
func localSSHClient(t *testing.T, s *Server) *gossh.Client {
	t.Helper()
	server, a := net.Pipe()
	b, client := net.Pipe()
	forward := func(to, from net.Conn) {
		_, _ = io.Copy(to, from)
		_ = to.Close()
	}
	go forward(a, b)
	go forward(b, a)
	go s.server.HandleConn(server)
	signer := s.server.HostSigners[0]
	conn, chans, reqs, err := gossh.NewClientConn(client, "local", &gossh.ClientConfig{
		User: "test", Auth: []gossh.AuthMethod{gossh.PublicKeys(signer)}, HostKeyCallback: gossh.FixedHostKey(signer.PublicKey()),
	})
	if err != nil {
		_ = client.Close()
		t.Fatal(err)
	}
	sshClient := gossh.NewClient(conn, chans, reqs)
	cleanupTransport(t, sshClient)
	return sshClient
}

func TestShutdownDisconnectsActiveGameBeforeDrainingSaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := singleSessionServer(t)
		started, canceled, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
		s.server.Handler = channelGame(func(sess ssh.Session) {
			close(started)
			<-sess.Context().Done()
			close(canceled)
			<-finish
		})
		client := localSSHClient(t, s)
		game, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		if err := game.Shell(); err != nil {
			t.Fatal(err)
		}
		<-started
		then := time.Now()
		done := make(chan error, 1)
		go func() { done <- s.disconnectSessions() }()
		<-canceled // The idle client never requested a disconnect.
		select {
		case err := <-done:
			t.Fatalf("returned before game cleanup: %v", err)
		default:
		}
		close(finish)
		if err = <-done; err != nil || !time.Now().Equal(then) {
			t.Fatalf("session drain took %s, error %v", time.Since(then), err)
		}
		synctest.Wait()
		if s.Metrics().SessionsActive != 0 || s.admission.acquireSession() {
			t.Fatal("game admission remained open after shutdown")
		}
	})
}

func TestShutdownLeavesSaveBudgetWhenSessionCleanupStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := singleSessionServer(t)
		if !s.admission.acquireSession() {
			t.Fatal("expected a session slot")
		}
		defer s.admission.releaseSession()
		then := time.Now()
		if err := s.disconnectSessions(); err == nil || time.Since(then) != sessionDrainTimeout {
			t.Fatalf("stalled session drain: %v after %s", err, time.Since(then))
		}
	})
}

func TestShutdownDisconnectsIncompleteHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := singleSessionServer(t)
		local, peer := net.Pipe()
		cleanupTransport(t, peer)
		go s.server.HandleConn(local)
		greeting := make([]byte, 255)
		if n, err := peer.Read(greeting); err != nil || !strings.HasPrefix(string(greeting[:n]), "SSH-2.0-") {
			t.Fatalf("handshake greeting %q: %v", greeting[:n], err)
		}
		then := time.Now()
		if err := s.disconnectSessions(); err != nil {
			t.Fatal(err)
		}
		if _, err := peer.Read(greeting); !errors.Is(err, io.EOF) || !time.Now().Equal(then) {
			t.Fatalf("handshake did not close immediately: %v after %s", err, time.Since(then))
		}
	})
}

func TestSessionChannelLifetime(t *testing.T) {
	s := singleSessionServer(t)
	synctest.Test(t, func(t *testing.T) {
		started, canceled, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
		s.server.Handler = channelGame(func(sess ssh.Session) {
			close(started)
			<-sess.Context().Done()
			close(canceled)
			<-finish
		})
		client := localSSHClient(t, s)
		open := func() *gossh.Session {
			t.Helper()
			session, err := client.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			return session
		}
		expectFull := func() {
			t.Helper()
			_, err := client.NewSession()
			var reason *gossh.OpenChannelError
			if !errors.As(err, &reason) || reason.Reason != gossh.ResourceShortage {
				t.Fatalf("session at capacity: %v", err)
			}
		}
		pending := open()
		expectFull()
		if err := pending.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		playing := open()
		if err := playing.Shell(); err != nil {
			t.Fatal(err)
		}
		<-started
		if err := playing.Close(); err != nil {
			t.Fatal(err)
		}
		<-canceled
		expectFull() // Game cleanup still owns the slot, not the TCP connection.
		close(finish)
		synctest.Wait()
		last := open()
		if err := last.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if m := s.Metrics(); m.ConnectionsActive != 1 || m.SessionsActive != 0 || m.SessionsAccepted != 3 || m.SessionsRejected != 2 {
			t.Fatalf("channel accounting: %+v", m)
		}
	})
}

func TestAuthenticatedIdleDeadline(t *testing.T) {
	s := singleSessionServer(t)
	synctest.Test(t, func(t *testing.T) {
		client := localSSHClient(t, s)
		time.Sleep(4 * time.Minute)
		// Traffic after the handshake deadline resets idle time. The idle
		// disconnect below closes this session along with the transport.
		if _, err := client.NewSession(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		lastActivity := time.Now()
		_ = client.Wait()
		synctest.Wait()
		if elapsed := time.Since(lastActivity); elapsed != 5*time.Minute {
			t.Fatalf("idle connection closed after %s", elapsed)
		}
		if m := s.Metrics(); m.ConnectionsActive != 0 || m.SessionsActive != 0 {
			t.Fatalf("idle timeout retained capacity: %+v", m)
		}
	})
}
