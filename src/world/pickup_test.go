package world

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func testPickupDrop(t *testing.T, manager *Manager) (Session, GroundItem) {
	t.Helper()
	session := joinTestPlayer(t, manager, Player{ID: 1, Name: "Aria", AreaID: "meadow", X: 1, Y: 1})
	enemies := receiveSnapshot(t, session.Updates).Enemies
	if len(enemies) != 1 || !manager.DefeatEnemy(enemies[0].ID) {
		t.Fatal("expected one live slime")
	}
	drops := receiveSnapshot(t, session.Updates).Drops
	if len(drops) != 1 {
		t.Fatalf("slime dropped %#v", drops)
	}
	return session, drops[0]
}

func assertPickupMiss(t *testing.T, manager *Manager, id int64, token string) {
	t.Helper()
	err := manager.Pickup(id, token, func(PickupItem) error {
		t.Error("store called without an eligible drop")
		return nil
	})
	if err != nil {
		t.Fatalf("pickup miss: %v", err)
	}
}

// Return only after the callback starts, and hold it until the test supplies
// the storage outcome. The deadline also bounds a regression that runs the
// callback on the actor and prevents other world operations from completing.
func holdPickup(t *testing.T, manager *Manager, token string, storeErr error) (PickupItem, func() error) {
	t.Helper()
	entered := make(chan PickupItem, 1)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	t.Cleanup(resume)
	finished := make(chan error, 1)
	go func() {
		err := manager.Pickup(1, token, func(drop PickupItem) error {
			entered <- drop
			select {
			case <-release:
				return storeErr
			case <-time.After(5 * time.Second):
				return errors.New("timed out waiting for the world during storage")
			}
		})
		finished <- err
	}()
	select {
	case drop := <-entered:
		return drop, func() error { resume(); return <-finished }
	case err := <-finished:
		t.Fatalf("pickup returned before store was called: %v", err)
		return PickupItem{}, nil
	}
}

func TestPickupStoresExclusivelyOutsideActor(t *testing.T) {
	manager := newSlimeWorld(t)
	picker, original := testPickupDrop(t, manager)
	nearby := joinTestPlayer(t, manager, Player{ID: 2, Name: "Rowan", AreaID: "meadow", X: 1, Y: 1})
	distant := joinTestPlayer(t, manager, Player{ID: 3, Name: "Tara", AreaID: "meadow", X: 6, Y: 1})
	assertPickupMiss(t, manager, 1, "wrong token")
	assertPickupMiss(t, manager, 3, distant.Token)

	drop, finish := holdPickup(t, manager, picker.Token, nil)
	if drop.ItemKey != original.Item.ID || drop.MaxStack != original.Item.MaxStack {
		t.Fatalf("store received wrong drop: %#v", drop)
	}
	if drops := receiveSnapshot(t, nearby.Updates).Drops; len(drops) != 0 {
		t.Fatalf("claimed drop still visible: %#v", drops)
	}
	assertPickupMiss(t, manager, 2, nearby.Token)
	if err := manager.Leave(1, picker.Token); err != nil {
		t.Fatal(err)
	}
	if err := finish(); err != nil {
		t.Fatalf("storage failed after leaving: %v", err)
	}
	assertPickupMiss(t, manager, 2, nearby.Token)
}

func TestPickupFailureRestoresOriginalAfterSessionEnds(t *testing.T) {
	for _, end := range []string{"leave", "kick", "replace"} {
		t.Run(end, func(t *testing.T) {
			manager := newSlimeWorld(t)
			picker, original := testPickupDrop(t, manager)
			nearby := joinTestPlayer(t, manager, Player{ID: 2, Name: "Rowan", AreaID: "meadow", X: 1, Y: 1})
			full := errors.New("inventory full")
			_, finish := holdPickup(t, manager, picker.Token, full)
			var replacement Session
			switch end {
			case "leave":
				if err := manager.Leave(1, picker.Token); err != nil {
					t.Fatal(err)
				}
			case "kick":
				if _, err := manager.KickPlayer(1, "test"); err != nil {
					t.Fatal(err)
				}
			case "replace":
				replacement = joinTestPlayer(t, manager, Player{ID: 1, Name: "Aria", AreaID: "meadow", X: 6, Y: 1})
			}
			if err := finish(); !errors.Is(err, full) {
				t.Fatalf("pickup error = %v, want inventory full", err)
			}
			if end == "replace" {
				if _, ok := manager.AuthenticatedRole(1, replacement.Token); !ok {
					t.Fatal("rollback disrupted the replacement session")
				}
			}
			drops := receiveSnapshot(t, nearby.Updates).Drops
			if len(drops) != 1 {
				t.Fatalf("rollback left %d drops, want exactly one", len(drops))
			}
			got := drops[0]
			if got.ID != original.ID || got.AreaID != original.AreaID || got.X != original.X || got.Y != original.Y ||
				got.Item != original.Item {
				t.Fatalf("rollback changed drop: %#v, definition: %#v", got, got.Item)
			}
			stored := 0
			err := manager.Pickup(2, nearby.Token, func(PickupItem) error { stored++; return nil })
			if err != nil || stored != 1 {
				t.Fatalf("picking up rolled-back drop: stored %d, error %v", stored, err)
			}
			assertPickupMiss(t, manager, 2, nearby.Token)
		})
	}
}

func TestPickupSettlesBeforeWorldClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newSlimeWorld(t)
		picker, _ := testPickupDrop(t, manager)
		full := errors.New("inventory full")
		_, finish := holdPickup(t, manager, picker.Token, full)
		closed := make(chan error, 1)
		go func() { closed <- manager.Close() }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("Close returned with storage in flight: %v", err)
		default:
		}
		if err := manager.Pickup(1, picker.Token, func(PickupItem) error {
			t.Error("new pickup entered storage during shutdown")
			return nil
		}); !errors.Is(err, ErrWorldClosed) {
			t.Fatalf("pickup during shutdown error = %v", err)
		}
		if err := finish(); !errors.Is(err, full) {
			t.Fatalf("pickup returned %v during shutdown", err)
		}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}
