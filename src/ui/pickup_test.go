package ui

import (
	"context"
	"path/filepath"
	"testing"

	"sshrpg/src/domain"
	"sshrpg/src/enemy"
	"sshrpg/src/item"
	"sshrpg/src/persistence"
	"sshrpg/src/repository"
	"sshrpg/src/world"
)

// Lose the acknowledgement after the real receipt and inventory transaction commit.
type losePickupAck struct {
	repository.InventoryRepository
	disconnect func()
}

func (r losePickupAck) StorePickup(ctx context.Context, id int64, receipt, key string, stack int) (*domain.Economy, error) {
	inventory, err := r.InventoryRepository.StorePickup(ctx, id, receipt, key, stack)
	if err == nil {
		r.disconnect()
		return inventory, domain.ErrPickupUncertain
	}
	return inventory, err
}

func TestInterruptedPickupSurvivesDiscardedCommandResults(t *testing.T) {
	db, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	inventories := repository.NewInventoryRepository(db.ORM())
	gel := &item.Definition{ID: "gel", Name: "Gel", Type: item.TypeMaterial, MaxStack: 10}
	enemies, err := enemy.NewEnemies([]enemy.Definition{{
		ID: "slime", Name: "Slime", Visual: []string{"s"}, Health: 1, Experience: 1,
		Drops: []enemy.Drop{{Item: gel, Chance: 1}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	areas, err := world.NewAreas([]world.AreaDefinition{{
		ID: "meadow", Name: "Meadow", Layout: []string{"#####", "#...#", "#####"},
		Spawn: world.Point{X: 1, Y: 1}, EnemySpawns: []world.EnemySpawnDefinition{{
			EnemyID: "slime", X: 2, Y: 1, Width: 1, Height: 1, MaxEnemies: 1, RespawnSeconds: 60,
		}},
	}}, world.References{Enemies: enemies})
	if err != nil {
		t.Fatal(err)
	}
	manager := world.New(areas, nil, enemies, nil)
	t.Cleanup(func() { _ = manager.Close() })
	join := func() *gameModel {
		t.Helper()
		player := world.Player{ID: 1, Name: "Aria", AreaID: "meadow", X: 1, Y: 1}
		session, err := manager.JoinEconomy(t.Context(), player, inventories.LoadEconomy)
		if err != nil {
			t.Fatal(err)
		}
		m := newGameModel(Repositories{Inventories: inventories}, manager, nil, Identity{}, &domain.Character{ID: player.ID}, nil, t.Context())
		m.connection.session = session
		t.Cleanup(m.cancel)
		return m
	}
	first := join()
	snapshot := <-first.connection.session.Updates
	if len(snapshot.Enemies) != 1 || !manager.DefeatEnemy(snapshot.Enemies[0].ID) {
		t.Fatal("expected one loot-dropping enemy at spawn")
	}
	// Cancel the store, then discard the result as a stopped terminal would.
	cmd := first.pickup()
	first.cancel()
	cmd()

	// The second transaction commits, but the transport loses both the commit
	// acknowledgment and the terminal. Resolution must not need the session.
	second := join()
	second.repositories.Inventories = losePickupAck{inventories, second.cancel}
	result := second.pickup()().(pickupResultMsg)
	state := <-second.connection.session.Economy
	if result.err != nil || len(state.Inventory.Items) != 1 || state.Inventory.Items[0].Quantity != 1 {
		t.Fatalf("lost acknowledgment was not reconciled: %+v", result)
	}
	// Discard the result. A new terminal cannot claim the credited drop again.
	third := join()
	if retry := third.pickup()().(pickupResultMsg); retry.err != nil || retry.itemName != "" {
		t.Fatalf("credited drop was still claimable: %+v", retry)
	}
	stored, err := inventories.FindOrCreate(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Items) != 1 || stored.Items[0].ItemKey != gel.ID || stored.Items[0].Quantity != 1 {
		t.Fatalf("inventory after canceled pickup and retry = %+v, want one gel", stored.Items)
	}
}
