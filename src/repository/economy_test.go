package repository

import (
	"cmp"
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/uptrace/bun"

	"sshrpg/src/domain"
	"sshrpg/src/persistence"
	"sshrpg/src/quest"
)

func TestSQLiteEconomySnapshots(t *testing.T) {
	testEconomySnapshots(t, persistence.OpenSQLite, filepath.Join(t.TempDir(), "game.db"))
}

func TestPostgreSQLEconomySnapshots(t *testing.T) {
	testEconomySnapshots(t, persistence.OpenPostgreSQL, postgresTestDSN(t))
}

func testEconomySnapshots(t *testing.T, open func(string) (*persistence.Database, error), source string) {
	database, err := open(source)
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, database)
	db := database.ORM().(*bun.DB)
	ctx := t.Context()
	id := createIntegrationCharacter(t, database, "mixed").ID
	bag, quests, shop := NewInventoryRepository(db), NewQuestRepository(db), NewShopRepository(db)
	if _, err := bag.AddItem(ctx, id, "sword", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := bag.AddItems(ctx, id, "herb", 10, 4); err != nil {
		t.Fatal(err)
	}
	accept := func(key string) (*domain.Economy, error) {
		return quests.Accept(ctx, AcceptQuestParams{CharacterID: id, QuestID: key, GiverID: "keeper"})
	}
	base, err := accept("supply")
	if err != nil {
		t.Fatal(err)
	}
	definition := &quest.Definition{ID: "supply", Objective: quest.Objective{Item: questItem("herb"), Quantity: 2}, Reward: quest.Reward{Gold: 30}}
	type action struct {
		name  string
		run   func() (*domain.Economy, error)
		state *domain.Economy
	}
	actions := []action{
		{"buy", func() (*domain.Economy, error) { return shop.BuyItem(ctx, id, "herb", 10, 7) }, nil},
		{"complete", func() (*domain.Economy, error) { return quests.Complete(ctx, id, definition) }, nil},
		{"accept", func() (*domain.Economy, error) { return accept("errand") }, nil},
		{"equip", func() (*domain.Economy, error) { return bag.Equip(ctx, id, 1, "sword", "weapon") }, nil},
		{"pickup", func() (*domain.Economy, error) { return bag.StorePickup(ctx, id, "herb-receipt", "herb", 10) }, nil},
	}
	var next atomic.Int32
	runConcurrently(t, len(actions), func() error {
		a := &actions[next.Add(1)-1]
		snapshot, err := a.run()
		a.state = snapshot
		return err
	})
	if t.Failed() {
		t.FailNow()
	}

	// Replay only the observed commit order. Every individual return value,
	// not just the final database state, must match that prefix of actions.
	slices.SortFunc(actions, func(a, b action) int { return cmp.Compare(a.state.Revision, b.state.Revision) })
	gold, herbs, equipped := domain.DefaultStartingGold, 4, false
	wantQuests := map[string]domain.QuestStatus{"supply": domain.QuestActive}
	for i, a := range actions {
		switch a.name {
		case "buy":
			gold -= 7
			herbs++
		case "complete":
			gold += 30
			herbs -= 2
			wantQuests["supply"] = domain.QuestCompleted
		case "accept":
			wantQuests["errand"] = domain.QuestActive
		case "equip":
			equipped = true
		case "pickup":
			herbs++
		}
		s := a.state
		gotQuests := make(map[string]domain.QuestStatus)
		for _, q := range s.Quests {
			gotQuests[q.QuestID] = q.Status
		}
		if s.Revision != base.Revision+int64(i)+1 || s.Gold != gold || !reflect.DeepEqual(gotQuests, wantQuests) ||
			s.Inventory.CharacterID != id || len(s.Inventory.Items) != 2 || s.Inventory.Items[1].ItemKey != "herb" ||
			s.Inventory.Items[1].Quantity != herbs || s.Inventory.IsEquipped(1) != equipped {
			t.Fatalf("incoherent snapshot after %s: rev=%d gold=%d inventory=%+v quests=%v", a.name, s.Revision, s.Gold, s.Inventory, s.Quests)
		}
	}

	// Force a sale to commit between the queries of a standalone load on a
	// different connection. A statement-by-statement read would mix versions.
	db.SetMaxOpenConns(2)
	last := actions[len(actions)-1].state
	var sold *domain.Economy
	sale := sync.OnceFunc(func() {
		var err error
		sold, err = shop.SellItem(ctx, id, 2, "herb", 3)
		if err != nil {
			t.Fatal(err)
		}
	})
	reader := db.WithQueryHook(&betweenSelects{run: sale})
	loaded, err := NewInventoryRepository(reader).LoadEconomy(ctx, id)
	if err != nil || !reflect.DeepEqual(loaded, last) {
		t.Fatalf("read overlapped by sale: got %+v, want pre-sale snapshot %+v (err %v)", loaded, last, err)
	}
	sale() // A single-query implementation needs no interleaving.
	latest, err := bag.LoadEconomy(ctx, id)
	if err != nil || !reflect.DeepEqual(latest, sold) || latest.Revision != last.Revision+1 || latest.Gold != gold+3 {
		t.Fatalf("next read missing committed sale: %+v, %v", latest, err)
	}
}

type betweenSelects struct {
	selects int
	run     func()
}

func (h *betweenSelects) BeforeQuery(ctx context.Context, q *bun.QueryEvent) context.Context {
	if strings.HasPrefix(q.Query, "SELECT") {
		h.selects++
		if h.selects == 2 {
			h.run()
		}
	}
	return ctx
}

func (*betweenSelects) AfterQuery(context.Context, *bun.QueryEvent) {}
