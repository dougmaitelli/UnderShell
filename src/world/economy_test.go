package world

import (
	"context"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"sshrpg/src/domain"
)

func assertEconomy(t *testing.T, session Session, want *domain.Economy) {
	t.Helper()
	select {
	case got, open := <-session.Economy:
		if !open || !reflect.DeepEqual(got, want) {
			t.Fatalf("private economy = %+v, open=%t; want %+v", got, open, want)
		}
	case <-time.After(time.Second):
		t.Fatal("no private snapshot")
	}
}

func joinWithEconomy(t *testing.T, manager *Manager, player Player, state *domain.Economy) Session {
	t.Helper()
	session, err := manager.JoinEconomy(t.Context(), player, func(context.Context, int64) (*domain.Economy, error) {
		return state, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// Hold an admission just after its read takes a snapshot. The caller can
// now commit and publish, or start another admission, before releasing it.
func holdEconomyLoad(t *testing.T, manager *Manager, player Player, read *domain.Economy) (chan struct{}, <-chan Session) {
	t.Helper()
	entered, resume := make(chan struct{}), make(chan struct{})
	joined := make(chan Session, 1)
	go func() {
		s, err := manager.JoinEconomy(t.Context(), player, func(context.Context, int64) (*domain.Economy, error) {
			close(entered)
			<-resume
			return read, nil
		})
		if err != nil {
			t.Errorf("admission failed: %v", err)
		}
		joined <- s
	}()
	<-entered
	return resume, joined
}

func TestPublishDuringAdmission(t *testing.T) {
	for _, name := range []string{"offline", "replacement"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(testAreas(t), nil, nil, nil)
				defer closeTestWorld(t, m)
				p := Player{ID: 1, Name: "Aria"}
				initial := &domain.Economy{Inventory: &domain.Inventory{CharacterID: p.ID}}
				var old Session
				if name == "replacement" {
					old = joinWithEconomy(t, m, p, initial)
					assertEconomy(t, old, initial)
				}
				resume, admission := holdEconomyLoad(t, m, p, initial)
				committed := &domain.Economy{Revision: 1, Gold: 7, Inventory: initial.Inventory}
				published := make(chan struct{})
				go func() {
					m.PublishEconomy(p.ID, committed)
					close(published)
				}()
				synctest.Wait()
				close(resume)
				active := <-admission
				<-published
				assertEconomy(t, active, committed)
				if old.Economy != nil {
					assertEconomyClosed(t, old)
				}
			})
		})
	}
}

func TestDelayedAdmissionCannotReplaceNewerEconomy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(testAreas(t), nil, nil, nil)
		defer closeTestWorld(t, m)
		p := Player{ID: 1, Name: "Aria"}
		initial := &domain.Economy{Inventory: &domain.Inventory{CharacterID: 1}}
		resume, first := holdEconomyLoad(t, m, p, initial)
		committed := &domain.Economy{Revision: 1, Gold: 7, Inventory: initial.Inventory}
		second := make(chan Session, 1)
		go func() {
			s, err := m.JoinEconomy(t.Context(), p, func(context.Context, int64) (*domain.Economy, error) {
				return committed, nil
			})
			if err != nil {
				t.Errorf("second admission: %v", err)
			}
			second <- s
		}()
		synctest.Wait()
		close(resume)
		a, b := <-first, <-second
		if _, ok := m.AuthenticatedRole(p.ID, a.Token); ok {
			assertEconomy(t, a, committed)
		} else {
			assertEconomy(t, b, committed)
		}
	})
}

func TestCommittedPickupDeliveredPrivatelyAfterReplacement(t *testing.T) {
	m := newSlimeWorld(t)
	old, _ := testPickupDrop(t, m)
	observerState := &domain.Economy{Gold: 12, Inventory: &domain.Inventory{CharacterID: 2}}
	observer := joinWithEconomy(t, m, Player{ID: 2, Name: "Rowan"}, observerState)
	initial := &domain.Economy{Gold: 3, Inventory: &domain.Inventory{CharacterID: 1}}
	started, resume, done := make(chan PickupItem, 1), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		// There is no command result consumer on the originating terminal.
		_ = m.Pickup(1, old.Token, func(drop PickupItem) error {
			started <- drop
			select {
			case <-resume:
			case <-t.Context().Done():
				return t.Context().Err()
			}
			m.PublishEconomy(1, &domain.Economy{
				Revision: 1, Gold: initial.Gold,
				Inventory: &domain.Inventory{CharacterID: 1, Items: []domain.InventoryItem{{Slot: 1, ItemKey: drop.ItemKey, Quantity: 1}}},
				Quests:    []domain.CharacterQuest{{QuestID: "gel", Status: domain.QuestActive}},
			})
			return nil
		}, nil)
	}()
	var drop PickupItem
	select {
	case drop = <-started:
	case <-done:
		t.Fatal("pickup missed drop")
	}
	active := joinWithEconomy(t, m, Player{ID: 1, Name: "Aria"}, initial)
	close(resume)
	<-done
	assertEconomy(t, active, &domain.Economy{
		Revision: 1, Gold: 3,
		Inventory: &domain.Inventory{CharacterID: 1, Items: []domain.InventoryItem{{Slot: 1, ItemKey: drop.ItemKey, Quantity: 1}}},
		Quests:    []domain.CharacterQuest{{QuestID: "gel", Status: domain.QuestActive}},
	})
	assertEconomy(t, observer, observerState)
	assertEconomyClosed(t, old)
}

func assertEconomyClosed(t *testing.T, session Session) {
	t.Helper()
	select {
	case state, open := <-session.Economy:
		if open {
			t.Fatalf("disconnected session received %+v", state)
		}
	default:
		t.Fatal("disconnected session's economy stream remains open")
	}
}
