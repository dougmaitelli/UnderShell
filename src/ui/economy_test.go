package ui

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"sshrpg/src/domain"
	"sshrpg/src/item"
	"sshrpg/src/npc"
	"sshrpg/src/persistence"
	"sshrpg/src/quest"
	"sshrpg/src/repository"
	"sshrpg/src/world"
)

func economyTestModel(t *testing.T) (*gameModel, *item.Definition) {
	t.Helper()
	db, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "economy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repos := Repositories{Characters: repository.NewCharacterRepository(db.ORM()), Inventories: repository.NewInventoryRepository(db.ORM()),
		Shops: repository.NewShopRepository(db.ORM()), Quests: repository.NewQuestRepository(db.ORM())}
	character, err := repos.Characters.Create(t.Context(), repository.CreateCharacterParams{
		KeyFingerprint: "test:aria", PublicKeyType: "ssh-ed25519", PublicKey: "test", Name: "Aria",
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := item.NewItems([]item.Definition{{ID: "sword", Name: "Sword", Type: item.TypeEquipment, EquipmentSlot: item.SlotWeapon, Stats: item.EquipmentStats{Attack: 3}, MaxStack: 1}})
	if err != nil {
		t.Fatal(err)
	}
	sword, _ := items.Item("sword")
	areas, err := world.NewAreas([]world.AreaDefinition{{ID: "town", Name: "Town", Layout: []string{"###", "#.#", "###"}, Spawn: world.Point{X: 1, Y: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	w := world.New(areas, items, nil, nil)
	t.Cleanup(func() { _ = w.Close() })
	m := newGameModel(repos, w, nil, Identity{}, character, nil, t.Context())
	t.Cleanup(m.cancel)
	m.connection.session, err = w.JoinEconomy(t.Context(), world.Player{ID: character.ID, Name: character.Name}, repos.Inventories.LoadEconomy)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(waitForEconomy(m.connection.session.Economy)())
	return m, sword
}

func TestReversedShopAndQuestResultsKeepNewestEconomy(t *testing.T) {
	m, sword := economyTestModel(t)
	economy := m.connection.session.Economy
	mission := &quest.Definition{ID: "supplies", Name: "Supplies", Objective: quest.Objective{Item: sword, Quantity: 1}, Reward: quest.Reward{Gold: 20}}
	if msg := m.acceptQuest(mission, "smith")().(questInteractionMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	m.Update(waitForEconomy(economy)())
	buy := m.buyShopItem(npc.ShopItem{Item: sword, BuyPrice: 7})().(shopTradeMsg)
	if buy.err != nil {
		t.Fatal(buy.err)
	}
	older := waitForEconomy(economy)()
	handin := m.completeQuest(mission)().(questInteractionMsg)
	if handin.err != nil {
		t.Fatal(handin.err)
	}
	m.Update(waitForEconomy(economy)())
	m.Update(handin)
	m.Update(older)
	m.Update(buy)
	if len(m.inventory.Items) != 0 || m.character.Gold != domain.DefaultStartingGold-7+20 || m.quests.progress[mission.ID].Status != domain.QuestCompleted {
		t.Fatalf("late purchase resurrected older state: inventory=%+v gold=%d quest=%+v", m.inventory, m.character.Gold, m.quests.progress[mission.ID])
	}
}

type observeEquipCommit struct {
	repository.InventoryRepository
	committed chan<- error
}

func (r observeEquipCommit) Equip(ctx context.Context, id int64, slot int, key, equipmentSlot string) (*domain.Economy, error) {
	state, err := r.InventoryRepository.Equip(ctx, id, slot, key, equipmentSlot)
	r.committed <- err
	return state, err
}

func TestEquipmentCommitDuringReplacementAdmission(t *testing.T) {
	m, sword := economyTestModel(t)
	inv := m.repositories.Inventories
	id := m.character.ID
	state, err := inv.AddItem(t.Context(), id, sword.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	loaded, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	joined := make(chan worldJoinedMsg, 1)
	go func() {
		s, err := m.world.JoinEconomy(t.Context(), world.Player{ID: id, Name: "Aria"}, func(ctx context.Context, id int64) (*domain.Economy, error) {
			before, err := inv.LoadEconomy(ctx, id)
			close(loaded)
			<-release // The admission read predates the equipment commit.
			return before, err
		})
		joined <- worldJoinedMsg{session: s, err: err}
	}()
	<-loaded
	committed := make(chan error, 1)
	m.repositories.Inventories = observeEquipCommit{inv, committed}
	cmd := m.toggleEquipment(InventoryItemView{Item: state.Inventory.Items[0], Definition: sword})
	finished := make(chan struct{})
	go func() { cmd(); close(finished) }() // No Update: the old terminal never receives the result.
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
	resume()
	result := <-joined
	if result.err != nil {
		t.Fatal(result.err)
	}
	<-finished
	current := <-result.session.Economy
	live, err := m.world.FindOnlinePlayerByID(id)
	if err != nil || live.EquipmentStats.Attack != 3 || current.Revision <= state.Revision || !current.Inventory.IsEquipped(state.Inventory.Items[0].Slot) {
		t.Fatalf("replacement lost committed equipment: state=%+v player=%+v err=%v", current, live, err)
	}
}
