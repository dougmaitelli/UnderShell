package world

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"sshrpg/src/domain"
)

func joinTestPlayer(t *testing.T, m *Manager, p Player) Session {
	t.Helper()
	session, err := m.JoinContext(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func closeTestWorld(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.Close(); err != nil {
		t.Error(err)
	}
}

type checkpointMemory struct {
	mu     sync.Mutex
	stored domain.CharacterCheckpoint
	before func(context.Context, domain.CharacterCheckpoint) error
}

func (s *checkpointMemory) LoadCheckpoint(context.Context, int64) (domain.CharacterCheckpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stored, nil
}

func (s *checkpointMemory) SaveCheckpoint(ctx context.Context, _ int64, state domain.CharacterCheckpoint) error {
	if s.before != nil {
		if err := s.before(ctx, state); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stored = state
	return nil
}

func TestCanceledReconnectKeepsOriginalSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		initial := domain.CharacterCheckpoint{AreaID: "meadow", X: 1, Y: 1, Level: 1}
		store := &checkpointMemory{stored: initial}
		m := NewPersistent(testAreas(t), nil, nil, nil, store)
		defer closeTestWorld(t, m)
		p := Player{ID: 1, Name: "Aria"}
		original := joinTestPlayer(t, m, p)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if s, err := m.JoinContext(ctx, p); !errors.Is(err, context.Canceled) || s.Token != "" {
			t.Fatalf("pre-canceled reconnect: token %q, err %v", s.Token, err)
		}

		// Pause at the channel handoff, before the real actor decides membership.
		// Both requests have already acquired a pin on the original checkpoint.
		gate := &Manager{events: make(chan any), saves: m.saves, done: m.done}
		for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			result := make(chan joinResult, 1)
			go func() {
				s, err := gate.JoinContext(ctx, p)
				result <- joinResult{session: s, err: err}
			}()
			req := <-gate.events
			if want == context.Canceled {
				cancel()
			}
			<-ctx.Done()
			m.events <- req
			got := <-result
			cancel()
			if !errors.Is(got.err, want) || got.session.Token != "" {
				t.Fatalf("reconnect after handoff: token %q, err %v; want %v", got.session.Token, got.err, want)
			}
		}
		if _, ok := m.AuthenticatedRole(p.ID, original.Token); !ok {
			t.Fatal("original token no longer authorizes the player")
		}
		select {
		case reason := <-original.Kicked:
			t.Fatalf("original terminal was kicked: %q", reason)
		default:
		}
		if err := m.Leave(p.ID, original.Token); err != nil {
			t.Fatal(err)
		}
		// A rejected pin must not keep the cached checkpoint alive after logout.
		initial.Level = 2
		if err := store.SaveCheckpoint(t.Context(), p.ID, initial); err != nil {
			t.Fatal(err)
		}
		retry := joinTestPlayer(t, m, p)
		if got := receiveSnapshot(t, retry.Updates).Players[0].Level; got != initial.Level {
			t.Fatalf("fresh login loaded cached level %d, want %d", got, initial.Level)
		}
	})
}

func TestCheckpointOrdersMutationsAcrossReconnectAndShutdown(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	store := &checkpointMemory{stored: domain.CharacterCheckpoint{AreaID: "meadow", X: 1, Y: 1, Level: 1}}
	store.before = func(ctx context.Context, state domain.CharacterCheckpoint) error {
		if state.Level == 1 { // Hold the old movement write while XP and skills advance.
			close(started)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
			}
		}
		return nil
	}
	m := NewPersistent(testAreas(t), nil, nil, nil, store)
	defer closeTestWorld(t, m)
	defer unblock()
	player := Player{ID: 1, Name: "Aria"}
	session := joinTestPlayer(t, m, player)
	m.Move(1, session.Token, 1, 0)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("movement did not reach storage")
	}
	if _, err := m.GrantLevels("Aria", 2); err != nil {
		t.Fatal(err)
	}
	m.SpendSkillPoint(1, session.Token, "attack")
	left := make(chan error, 1)
	go func() { left <- m.Leave(1, session.Token) }()
	for range session.Updates { // Membership released; storage is still blocked.
	}
	replacement := joinTestPlayer(t, m, player)
	snapshot := receiveSnapshot(t, replacement.Updates)
	p := snapshot.Players[0]
	if p.AreaID != "cavern" || p.Level != 3 || p.Attack != 1 || p.SkillPoints != 1 {
		t.Fatalf("reconnect restored stale state: %+v", p)
	}
	// Closing a waiter's context must not cancel the outstanding write.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.FlushCharacter(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled flush = %v", err)
	}
	unblock()
	if err := <-left; err != nil {
		t.Fatal(err)
	}
	m.Move(1, replacement.Token, 1, 0)
	closeTestWorld(t, m)
	want := domain.CharacterCheckpoint{AreaID: "cavern", X: 2, Y: 1, Level: 3, Attack: 1, SkillPoints: 1}
	if state, _ := store.LoadCheckpoint(t.Context(), 1); state != want {
		t.Fatalf("last saved checkpoint = %+v, want %+v", state, want)
	}
}

func TestFailedCheckpointSurvivesDisconnect(t *testing.T) {
	unavailable := errors.New("storage unavailable")
	store := &checkpointMemory{stored: domain.CharacterCheckpoint{AreaID: "meadow", X: 1, Y: 1, Level: 1}}
	var attempts int
	store.before = func(context.Context, domain.CharacterCheckpoint) error {
		attempts++
		if attempts == 1 {
			return unavailable
		}
		return nil
	}
	m := NewPersistent(testAreas(t), nil, nil, nil, store)
	defer closeTestWorld(t, m)
	s := joinTestPlayer(t, m, Player{ID: 1, Name: "Aria"})
	m.Move(1, s.Token, 1, 0)
	if err := m.Leave(1, s.Token); !errors.Is(err, unavailable) {
		t.Fatalf("failed disconnect flush = %v", err)
	}
	s = joinTestPlayer(t, m, Player{ID: 1, Name: "Aria"})
	assertPlayer(t, receiveSnapshot(t, s.Updates), 1, "cavern", 1, 1)
	closeTestWorld(t, m)
	if state, _ := store.LoadCheckpoint(t.Context(), 1); state.AreaID != "cavern" {
		t.Fatalf("failed save was dropped instead of retried: %+v", state)
	}
}

func TestGrantFlushAfterFailedMovementCheckpoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		initial := domain.CharacterCheckpoint{AreaID: "meadow", X: 1, Y: 1, Level: 1}
		store := &checkpointMemory{stored: initial}
		moveErr := errors.New("movement save failed")
		store.before = func(_ context.Context, state domain.CharacterCheckpoint) error {
			if state.Level == initial.Level {
				return moveErr
			}
			return nil
		}
		m := NewPersistent(testAreas(t), nil, nil, nil, store)
		defer closeTestWorld(t, m)
		s := joinTestPlayer(t, m, Player{ID: 1, Name: "Aria"})
		m.Move(1, s.Token, 1, 0)
		if err := m.FlushCharacter(t.Context(), 1); !errors.Is(err, moveErr) {
			t.Fatalf("movement flush = %v, want %v", err, moveErr)
		}

		// The worker is backing off. The grant must wait for a checkpoint
		// that includes it, not inherit the preceding movement error.
		if _, err := m.GrantLevels("Aria", 1); err != nil {
			t.Fatal(err)
		}
		if err := m.FlushCharacter(t.Context(), 1); err != nil {
			t.Fatalf("grant flush = %v", err)
		}
		want := domain.CharacterCheckpoint{AreaID: "cavern", X: 1, Y: 1, Level: 2, SkillPoints: 1}
		if got, _ := store.LoadCheckpoint(t.Context(), 1); got != want {
			t.Fatalf("grant acknowledged with stored checkpoint %+v, want %+v", got, want)
		}
	})
}

func TestCloseReportsUnpersistedCheckpoint(t *testing.T) {
	unavailable := errors.New("storage unavailable")
	store := &checkpointMemory{before: func(context.Context, domain.CharacterCheckpoint) error { return unavailable }}
	m := NewPersistent(testAreas(t), nil, nil, nil, store)
	joinTestPlayer(t, m, Player{ID: 1, Name: "Aria"}) // Initial placement also needs a checkpoint.
	if err := m.Close(); !errors.Is(err, unavailable) {
		t.Fatalf("shutdown with unsaved character = %v", err)
	}
}

// Delay one login after its DB read, while another session joins, advances,
// saves, and leaves. Even a completed save must not let the stale read win.
type delayedLoginStore struct {
	checkpointMemory
	first  atomic.Bool
	read   chan struct{}
	resume chan struct{}
}

func (s *delayedLoginStore) LoadCheckpoint(ctx context.Context, id int64) (domain.CharacterCheckpoint, error) {
	state, err := s.checkpointMemory.LoadCheckpoint(ctx, id)
	if s.first.CompareAndSwap(false, true) {
		close(s.read)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return domain.CharacterCheckpoint{}, ctx.Err()
		}
	}
	return state, err
}

func TestLateLoginReadCannotRollBackSavedProgress(t *testing.T) {
	store := &delayedLoginStore{read: make(chan struct{}), resume: make(chan struct{})}
	m := NewPersistent(testAreas(t), nil, nil, nil, store)
	defer closeTestWorld(t, m)
	resume := sync.OnceFunc(func() { close(store.resume) })
	defer resume()
	p := Player{ID: 1, Name: "Aria"}
	joined := make(chan error, 1)
	go func() {
		_, err := m.JoinContext(t.Context(), p)
		joined <- err
	}()
	<-store.read
	first := joinTestPlayer(t, m, p)
	if _, err := m.GrantLevels("Aria", 3); err != nil {
		t.Fatal(err)
	}
	if err := m.Leave(1, first.Token); err != nil {
		t.Fatal(err)
	}
	resume()
	if err := <-joined; err != nil {
		t.Fatal(err)
	}
	got, err := m.FindOnlinePlayer("Aria")
	if err != nil || got.Level != 4 || got.SkillPoints != 3 {
		t.Fatalf("delayed login: %+v, %v", got, err)
	}
}
