package ui

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"sshrpg/src/domain"
	"sshrpg/src/item"
	"sshrpg/src/persistence"
	"sshrpg/src/repository"
	"sshrpg/src/world"
)

// Interpose only after the real SQLite debit commits, before the command can heal.
type inventoryAfterDebit struct {
	repository.InventoryRepository
	after func()
}

func (r inventoryAfterDebit) ConsumeItem(ctx context.Context, id int64, slot int, key string) (*domain.Economy, error) {
	inv, err := r.InventoryRepository.ConsumeItem(ctx, id, slot, key)
	if err == nil {
		r.after()
	}
	return inv, err
}

func TestPotionSettlement(t *testing.T) {
	items, err := item.NewItems([]item.Definition{{
		ID: "potion", Name: "Potion", Type: item.TypeConsumable, MaxStack: 10,
		Effects: []item.Effect{{Type: item.EffectRestoreHealth, Amount: 5}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	potion, _ := items.Item("potion")
	areas, err := world.NewAreas([]world.AreaDefinition{{
		ID: "town", Name: "Town", Layout: []string{"###", "#.#", "###"}, Spawn: world.Point{X: 1, Y: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		health, wantHP int
		wantQuantity   int
	}{
		{"healed", 3, 8, 0},
		{"already full", 10, 10, 1},
		{"terminal canceled before leave", 3, 3, 1},
		{"disconnected", 3, 0, 1},
		{"session replaced", 3, 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "game.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			inv := repository.NewInventoryRepository(db.ORM())
			initial, err := inv.AddItem(t.Context(), 1, potion.ID, potion.MaxStack)
			if err != nil {
				t.Fatal(err)
			}
			w := world.New(areas, items, nil, nil)
			t.Cleanup(func() { _ = w.Close() })
			player := world.Player{ID: 1, Name: "Aria", AreaID: "town", X: 1, Y: 1, Health: tc.health, MaxHealth: 10}
			session, err := w.JoinContext(t.Context(), player)
			if err != nil {
				t.Fatal(err)
			}
			parent, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			debited := false
			store := inventoryAfterDebit{inv, func() {
				debited = true
				switch tc.name {
				case "terminal canceled before leave":
					disconnect()
				case "disconnected":
					disconnect()
					if err := w.Leave(player.ID, session.Token); err != nil {
						t.Fatal(err)
					}
				case "session replaced":
					// The old terminal hasn't received its kick yet: the original token must still be rejected.
					if _, err := w.JoinContext(t.Context(), player); err != nil {
						t.Fatal(err)
					}
				}
			}}
			m := newGameModel(Repositories{Inventories: store}, w, nil, Identity{}, &domain.Character{ID: player.ID}, initial.Inventory, parent)
			defer m.cancel()
			m.connection.session = session
			// Discard the command result; the old UI may no longer process messages.
			m.useConsumable(InventoryItemView{Item: initial.Inventory.Items[0], Definition: potion})()
			if !debited {
				t.Fatal("potion debit did not commit")
			}
			saved, err := inv.FindOrCreate(t.Context(), player.ID)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for _, stack := range saved.Items {
				if stack.ItemKey == potion.ID {
					got += stack.Quantity
				}
			}
			if got != tc.wantQuantity {
				t.Fatalf("stored potion quantity = %d, want %d", got, tc.wantQuantity)
			}
			live, err := w.FindOnlinePlayerByID(player.ID)
			if tc.name == "disconnected" {
				if !errors.Is(err, world.ErrPlayerNotOnline) {
					t.Fatalf("disconnected player still present: %+v, %v", live, err)
				}
			} else if err != nil || live.Health != tc.wantHP {
				t.Fatalf("live health = %d, %v; want %d", live.Health, err, tc.wantHP)
			}
		})
	}
}
