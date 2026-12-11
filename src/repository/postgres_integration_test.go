package repository

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"sshrpg/src/domain"
	"sshrpg/src/item"
	"sshrpg/src/persistence"
	"sshrpg/src/quest"
)

func TestPostgreSQLConcurrentEconomicTransitions(t *testing.T) {
	database, err := persistence.OpenPostgreSQL(postgresTestDSN(t))
	if err != nil {
		t.Fatalf("open PostgreSQL: %v", err)
	}
	closeDatabase(t, database)

	t.Run("checkpoint and first purchase", func(t *testing.T) {
		ctx := context.Background()
		character := createIntegrationCharacter(t, database, "checkpoint")
		characters := NewCharacterRepository(database.ORM())
		shops := NewShopRepository(database.ORM())
		checkpoint := domain.CharacterCheckpoint{AreaID: "cavern", X: 4, Y: 9, Level: 3, Experience: 17}
		var purchaseStarted atomic.Bool
		runConcurrently(t, 2, func() error {
			if purchaseStarted.Swap(true) {
				return characters.SaveCheckpoint(ctx, character.ID, checkpoint)
			}
			_, err := shops.BuyItem(ctx, character.ID, "health_potion", 10, 7)
			return err
		})
		loaded, err := characters.LoadCheckpoint(ctx, character.ID)
		if err != nil {
			t.Fatal(err)
		}
		if loaded != checkpoint {
			t.Fatalf("checkpoint after purchase = %+v, want %+v", loaded, checkpoint)
		}
		state, err := NewInventoryRepository(database.ORM()).LoadEconomy(ctx, character.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state.Gold != domain.DefaultStartingGold-7 || state.Revision != 1 {
			t.Fatalf("economy after checkpoint and purchase = %+v", state)
		}
	})

	t.Run("sale", func(t *testing.T) {
		ctx := context.Background()
		character := createIntegrationCharacter(t, database, "sale")
		inventories := NewInventoryRepository(database.ORM())
		const sales = 20
		inventory, err := inventories.AddItems(
			ctx, character.ID, "slime_gel", sales, sales,
		)
		if err != nil {
			t.Fatal(err)
		}
		slot := inventory.Inventory.Items[0].Slot
		shops := NewShopRepository(database.ORM())
		runConcurrently(t, sales, func() error {
			_, err := shops.SellItem(ctx, character.ID, slot, "slime_gel", 3)
			return err
		})

		stored, err := inventories.LoadEconomy(ctx, character.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(stored.Inventory.Items) != 0 {
			t.Fatalf("concurrent sales left inventory: %#v", stored.Inventory.Items)
		}
		wantGold := domain.DefaultStartingGold + sales*3
		if stored.Gold != wantGold || stored.Revision != sales+1 {
			t.Fatalf("economy after competing sales = %+v", stored)
		}
	})

	t.Run("last unit can only be consumed once", func(t *testing.T) {
		ctx := context.Background()
		character := createIntegrationCharacter(t, database, "consume")
		inventories := NewInventoryRepository(database.ORM())
		inventory, err := inventories.AddItem(ctx, character.ID, "health_potion", 10)
		if err != nil {
			t.Fatal(err)
		}
		slot := inventory.Inventory.Items[0].Slot
		var used atomic.Int32
		runConcurrently(t, 12, func() error {
			_, err := inventories.ConsumeItem(ctx, character.ID, slot, "health_potion")
			if errors.Is(err, ErrItemNotOwned) {
				return nil
			}
			if err == nil {
				used.Add(1)
			}
			return err
		})
		if used.Load() != 1 {
			t.Fatalf("one potion produced %d successful uses", used.Load())
		}
		empty, err := inventories.FindOrCreate(ctx, character.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(empty.Items) != 0 {
			t.Fatalf("last consumed item remained: %#v", empty.Items)
		}
	})

	t.Run("overlapping grants sales and uses", func(t *testing.T) {
		ctx := t.Context()
		character := createIntegrationCharacter(t, database, "mixed")
		inventories := NewInventoryRepository(database.ORM())
		shops := NewShopRepository(database.ORM())
		const n, price = 8, 3
		const key, maxStack = "health_potion", 3 * n
		// Enough for all sales and uses, even if every grant runs last.
		inventory, err := inventories.AddItems(ctx, character.ID, key, maxStack, 2*n)
		if err != nil {
			t.Fatal(err)
		}
		slot := inventory.Inventory.Items[0].Slot
		var next atomic.Int32
		runConcurrently(t, 3*n, func() error {
			switch next.Add(1) % 3 {
			case 0:
				_, err := inventories.ConsumeItem(ctx, character.ID, slot, key)
				return err
			case 1:
				_, err := inventories.AddItem(ctx, character.ID, key, maxStack)
				return err
			default:
				_, err := shops.SellItem(ctx, character.ID, slot, key, price)
				return err
			}
		})
		stored, err := inventories.LoadEconomy(ctx, character.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(stored.Inventory.Items) != 1 || stored.Inventory.Items[0].ItemKey != key || stored.Inventory.Items[0].Quantity != n {
			t.Fatalf("expected %d potions after grants, sales and uses; got %+v", n, stored.Inventory.Items)
		}
		if want := domain.DefaultStartingGold + n*price; stored.Gold != want || stored.Revision != 1+3*n {
			t.Fatalf("economy after overlapping mutations = %+v", stored)
		}
	})

	t.Run("quest completion", func(t *testing.T) {
		ctx := context.Background()
		character := createIntegrationCharacter(t, database, "quest")
		inventories := NewInventoryRepository(database.ORM())
		if _, err := inventories.AddItems(
			ctx, character.ID, "slime_gel", 10, 2,
		); err != nil {
			t.Fatal(err)
		}
		quests := NewQuestRepository(database.ORM())
		if _, err := quests.Accept(ctx, AcceptQuestParams{
			CharacterID: character.ID,
			QuestID:     "concurrent_quest",
			GiverID:     "tester",
		}); err != nil {
			t.Fatal(err)
		}
		definition := &quest.Definition{
			ID: "concurrent_quest",
			Objective: quest.Objective{
				Item: &item.Definition{ID: "slime_gel"}, Quantity: 2,
			},
			Reward: quest.Reward{Gold: 40},
		}
		var completed atomic.Int32
		runConcurrently(t, 2, func() error {
			_, err := quests.Complete(ctx, character.ID, definition)
			if err == nil {
				completed.Add(1)
				return nil
			}
			if errors.Is(err, ErrQuestNotActive) {
				return nil
			}
			return err
		})
		if completed.Load() != 1 {
			t.Fatalf("successful completion claims = %d, want 1", completed.Load())
		}
		state, err := inventories.LoadEconomy(ctx, character.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state.Gold != domain.DefaultStartingGold+40 || state.Revision != 3 {
			t.Fatalf("economy after competing quest completions = %+v", state)
		}
	})

	t.Run("inventory mutation", func(t *testing.T) {
		ctx := context.Background()
		character := createIntegrationCharacter(t, database, "inventory")
		inventories := NewInventoryRepository(database.ORM())
		const additions = 40
		const maxStack = 7
		runConcurrently(t, additions, func() error {
			_, err := inventories.AddItem(
				ctx, character.ID, "slime_gel", maxStack,
			)
			return err
		})
		stored, err := inventories.FindOrCreate(ctx, character.ID)
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, stack := range stored.Items {
			if stack.Quantity < 1 || stack.Quantity > maxStack {
				t.Fatalf("invalid concurrent stack: %#v", stack)
			}
			total += stack.Quantity
		}
		if total != additions {
			t.Fatalf("stored quantity = %d, want %d", total, additions)
		}
	})
}

func createIntegrationCharacter(
	t *testing.T,
	database *persistence.Database,
	suffix string,
) *domain.Character {
	t.Helper()
	key := fmt.Sprintf("%s-%s", t.Name(), suffix)
	character, err := NewCharacterRepository(database.ORM()).Create(
		context.Background(),
		CreateCharacterParams{
			KeyFingerprint: "SHA256:" + key,
			PublicKeyType:  "ssh-ed25519",
			PublicKey:      "key-" + key,
			Name:           integrationCharacterName(suffix),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	return character
}

func integrationCharacterName(suffix string) string {
	switch suffix {
	case "checkpoint":
		return "PgTraveler"
	case "sale":
		return "PgSeller"
	case "quest":
		return "PgQuester"
	case "consume":
		return "PgConsumer"
	case "mixed":
		return "PgTrader"
	default:
		return "PgKeeper"
	}
}

func runConcurrently(t *testing.T, count int, operation func() error) {
	t.Helper()
	start := make(chan struct{})
	errs := make(chan error, count)
	var workers sync.WaitGroup
	for range count {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			errs <- operation()
		}()
	}
	close(start)
	workers.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent operation: %v", err)
		}
	}
}
