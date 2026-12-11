package world

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"sshrpg/src/domain"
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
	}, nil)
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
		}, nil)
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
	if drop.Receipt == "" || drop.ItemKey != original.Item.ID || drop.MaxStack != original.Item.MaxStack {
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
			err := manager.Pickup(2, nearby.Token, func(PickupItem) error { stored++; return nil }, nil)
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
		}, nil); !errors.Is(err, ErrWorldClosed) {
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

func TestPickupResolvesLostAcknowledgement(t *testing.T) {
	for _, credited := range []bool{false, true} {
		t.Run(fmt.Sprintf("credited=%t", credited), func(t *testing.T) {
			manager := newSlimeWorld(t)
			picker, _ := testPickupDrop(t, manager)
			ambiguous := fmt.Errorf("lost acknowledgement: %w", domain.ErrPickupUncertain)
			var receipt string
			err := manager.Pickup(1, picker.Token, func(item PickupItem) error {
				receipt = item.Receipt
				return ambiguous
			}, func(key string) (bool, error) {
				if key == "" || key != receipt {
					t.Fatalf("resolved receipt %q, stored %q", key, receipt)
				}
				return credited, nil
			})
			if (err == nil) != credited || errors.Is(err, domain.ErrPickupUncertain) {
				t.Fatalf("credited=%t, pickup returned %v", credited, err)
			}
			reclaimed := false
			err = manager.Pickup(1, picker.Token, func(item PickupItem) error {
				reclaimed = true
				if item.Receipt == "" || item.Receipt == receipt {
					t.Fatalf("reclaim without a fresh receipt: %q", item.Receipt)
				}
				return nil
			}, nil)
			if reclaimed == credited || err != nil {
				t.Fatalf("credited=%t, reclaimed=%t, error=%v", credited, reclaimed, err)
			}
			assertPickupMiss(t, manager, 1, picker.Token)
		})
	}
}

func TestPickupRetriesUnavailableResolverAfterDisconnect(t *testing.T) {
	for _, credited := range []bool{false, true} {
		t.Run(fmt.Sprintf("credited=%t", credited), func(t *testing.T) { testPickupRetry(t, credited) })
	}
}

func testPickupRetry(t *testing.T, credited bool) {
	synctest.Test(t, func(t *testing.T) {
		manager := newSlimeWorld(t)
		picker, _ := testPickupDrop(t, manager)
		nearby := joinTestPlayer(t, manager, Player{ID: 2, Name: "Rowan", AreaID: "meadow", X: 1, Y: 1})
		ambiguous := fmt.Errorf("lost acknowledgement: %w", domain.ErrPickupUncertain)
		var receipt string
		var attempts int
		resolving := make(chan struct{})
		release := make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		defer resume()
		err := manager.Pickup(1, picker.Token, func(item PickupItem) error {
			receipt = item.Receipt
			return ambiguous
		}, func(key string) (bool, error) {
			if key == "" || key != receipt {
				t.Errorf("resolved receipt %q, stored %q", key, receipt)
			}
			attempts++
			if attempts <= 2 {
				return false, errors.New("database offline")
			}
			close(resolving)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
				t.Error("world stopped responding during resolution")
			}
			return credited, nil
		})
		if err != ambiguous {
			t.Fatalf("pending pickup returned %v, want original store error", err)
		}
		if err := manager.Leave(1, picker.Token); err != nil {
			t.Fatal(err)
		}
		select {
		case <-resolving:
		case <-time.After(time.Minute):
			t.Fatal("still not retrying the unresolved claim")
		}
		// A blocked resolver must neither block the actor nor expose the drop.
		assertPickupMiss(t, manager, 2, nearby.Token)
		resume()
		synctest.Wait()
		reclaimed := false
		err = manager.Pickup(2, nearby.Token, func(PickupItem) error { reclaimed = true; return nil }, nil)
		if err != nil || reclaimed == credited {
			t.Fatalf("resolved after disconnect: credited=%t, reclaimed=%t, error=%v", credited, reclaimed, err)
		}
		assertPickupMiss(t, manager, 2, nearby.Token)
	})
}

func TestPickupCloseWhileResolverUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newSlimeWorld(t)
		picker, _ := testPickupDrop(t, manager)
		available := make(chan struct{})
		defer close(available)
		err := manager.Pickup(1, picker.Token, func(PickupItem) error {
			return domain.ErrPickupUncertain
		}, func(string) (bool, error) {
			select {
			case <-available:
				return true, nil
			default:
				return false, errors.New("database offline")
			}
		})
		if !errors.Is(err, domain.ErrPickupUncertain) {
			t.Fatalf("pending pickup returned %v", err)
		}
		closed := make(chan error, 1)
		go func() { closed <- manager.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Minute):
			t.Fatal("Close waited for the database to come back online")
		}
	})
}

func TestPickupPanicIsNotRollback(t *testing.T) {
	manager := newSlimeWorld(t)
	picker, _ := testPickupDrop(t, manager)
	func() {
		defer func() {
			if got := recover(); got != "store panic" {
				t.Fatalf("expected store panic, got %v", got)
			}
		}()
		_ = manager.Pickup(1, picker.Token, func(PickupItem) error { panic("store panic") }, nil)
	}()
	assertPickupMiss(t, manager, 1, picker.Token)
}
