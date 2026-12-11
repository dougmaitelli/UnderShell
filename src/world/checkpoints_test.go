package world

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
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
