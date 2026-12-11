package ui

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"sshrpg/src/admin"
	"sshrpg/src/domain"
	"sshrpg/src/persistence"
	"sshrpg/src/repository"
	"sshrpg/src/world"
)

type joinTestAccounts struct {
	repository.CharacterRepository
	check func(context.Context) error
}

func (a joinTestAccounts) AccessByID(ctx context.Context, _ int64) (domain.CharacterRole, bool, error) {
	if a.check != nil {
		return domain.CharacterRoleUser, false, a.check(ctx)
	}
	return domain.CharacterRoleUser, false, nil
}

func joinTestModel(t *testing.T, check func(context.Context) error) *gameModel {
	t.Helper()
	areas, err := world.NewAreas([]world.AreaDefinition{{
		ID: "meadow", Name: "Meadow", Spawn: world.Point{X: 1, Y: 1},
		Layout: []string{"#####", "#...#", "#####"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	manager := world.New(areas, nil, nil, nil)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	model := newGameModel(Repositories{}, manager, nil, Identity{}, &domain.Character{
		ID: 1, Name: "Aria",
	}, nil, t.Context())
	db, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	model.admin = admin.New(joinTestAccounts{check: check}, repository.NewInventoryRepository(db.ORM()), nil, manager)
	return model
}

func joinReplacement(t *testing.T, model *gameModel) world.Session {
	t.Helper()
	session, err := model.world.JoinContext(t.Context(), world.Player{
		ID: model.character.ID, Name: model.character.Name,
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func TestJoinCommandRunAfterTeardownCannotReplaceSession(t *testing.T) {
	model := joinTestModel(t, func(context.Context) error {
		return errors.New("admission attempted after teardown")
	})
	command := model.Init()
	model.leaveWorld() // Teardown must not wait for an unscheduled command.
	replacement := joinReplacement(t, model)
	if result := command().(worldJoinedMsg); !errors.Is(result.err, context.Canceled) {
		t.Fatalf("late admission error = %v, want cancellation", result.err)
	}
	if _, ok := model.world.AuthenticatedRole(model.character.ID, replacement.Token); !ok {
		t.Fatal("late command displaced the replacement session")
	}
}

func TestJoinTeardownCancelsAdmissionInProgress(t *testing.T) {
	entered := make(chan struct{})
	model := joinTestModel(t, func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	})
	command := model.Init()
	result := make(chan worldJoinedMsg, 1)
	go func() { result <- command().(worldJoinedMsg) }()
	select {
	case <-entered:
	case msg := <-result:
		t.Fatalf("join ended before admission: %v", msg.err)
	}
	model.leaveWorld()
	if msg := <-result; !errors.Is(msg.err, context.Canceled) {
		t.Fatalf("admission error = %v, want cancellation", msg.err)
	}
	if _, err := model.world.FindOnlinePlayerByID(model.character.ID); !errors.Is(err, world.ErrPlayerNotOnline) {
		t.Fatalf("online lookup after canceled admission: %v", err)
	}
}

func TestJoinTeardownWithoutMessageDelivery(t *testing.T) {
	model := joinTestModel(t, nil)
	msg := model.Init()().(worldJoinedMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	if _, ok := model.world.AuthenticatedRole(model.character.ID, msg.session.Token); !ok {
		t.Fatal("command did not admit the session")
	}
	// The terminal disconnected; Update never received msg.
	model.leaveWorld()
	if _, err := model.world.FindOnlinePlayerByID(model.character.ID); !errors.Is(err, world.ErrPlayerNotOnline) {
		t.Fatalf("online lookup after discarded join: %v", err)
	}
}

func TestJoinTeardownAfterReplacement(t *testing.T) {
	model := joinTestModel(t, nil)
	msg := model.Init()().(worldJoinedMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	replacement := joinReplacement(t, model)
	model.leaveWorld()
	if _, ok := model.world.AuthenticatedRole(model.character.ID, replacement.Token); !ok {
		t.Fatal("old terminal's teardown removed the replacement session")
	}
}

func TestJoinTeardownWhileAcceptedAdmissionIsReturning(t *testing.T) {
	model := joinTestModel(t, nil)
	player := world.Player{ID: model.character.ID, Name: model.character.Name}
	accepted := make(chan struct{})
	delayedAdmit := func(ctx context.Context, p world.Player) (world.Session, error) {
		session, err := model.admin.Admit(ctx, p)
		if err != nil {
			return world.Session{}, err
		}
		// Cancellation can no longer undo the actor's admission, even though
		// the caller has not received the token.
		close(accepted)
		<-ctx.Done()
		return session, nil
	}
	result := make(chan worldJoinedMsg, 1)
	go func() { result <- model.connection.admit(model.ctx, player, delayedAdmit) }()
	select {
	case <-accepted:
	case msg := <-result:
		t.Fatalf("join ended before acceptance: %v", msg.err)
	}
	model.leaveWorld()
	if msg := <-result; msg.err != nil {
		t.Fatal(msg.err)
	}
	if _, err := model.world.FindOnlinePlayerByID(player.ID); !errors.Is(err, world.ErrPlayerNotOnline) {
		t.Fatalf("online lookup after teardown overlapped acceptance: %v", err)
	}
}
