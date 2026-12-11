package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"sshrpg/src/domain"
	"sshrpg/src/item"
	"sshrpg/src/npc"
	"sshrpg/src/repository"
	"sshrpg/src/world"
)

func TestShopSellsAnyInventoryItemWithAnItemSellPrice(t *testing.T) {
	items, err := item.NewItems([]item.Definition{
		{
			ID: "potion", Name: "Potion",
			Type: item.TypeConsumable, SellPrice: 5,
			Effects:  []item.Effect{{Type: item.EffectRestoreHealth, Amount: 5}},
			MaxStack: 10,
		},
		{
			ID: "slime_gel", Name: "Slime Gel",
			Type: item.TypeMaterial, SellPrice: 2, MaxStack: 50,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	potion, _ := items.Item("potion")
	shop := shopState{npc: &npc.Definition{
		ID: "merchant", Name: "Mira", Type: npc.TypeShop,
		Stock: []npc.ShopItem{{Item: potion, BuyPrice: 10}},
	}}
	inventory := &domain.Inventory{
		CharacterID: 1,
		Items: []domain.InventoryItem{{
			Slot: 1, ItemKey: "slime_gel", Quantity: 4,
		}},
	}
	entries := shop.sellEntries(inventory, items)
	if len(entries) != 1 ||
		entries[0].Name != "Slime Gel" ||
		entries[0].SellPrice != 2 ||
		entries[0].Item.Quantity != 4 {
		t.Fatalf("sell entries = %#v", entries)
	}
}

func TestShopSellSelectionAfterInventoryRefresh(t *testing.T) {
	items, err := item.NewItems([]item.Definition{
		{ID: "ore", Name: "Ore", Type: item.TypeMaterial, SellPrice: 3, MaxStack: 10},
		{ID: "gem", Name: "Gem", Type: item.TypeMaterial, SellPrice: 9, MaxStack: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	areas, err := world.NewAreas([]world.AreaDefinition{{
		ID: "town", Name: "Town", Layout: []string{"###", "#.#", "###"}, Spawn: world.Point{X: 1, Y: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	w := world.New(areas, items, nil, nil)
	defer w.Close()
	ore := domain.InventoryItem{Slot: 1, ItemKey: "ore", Quantity: 1}
	gem := domain.InventoryItem{Slot: 2, ItemKey: "gem", Quantity: 1}
	replacement := domain.InventoryItem{Slot: 2, ItemKey: "ore", Quantity: 1}
	for _, tc := range []struct {
		name     string
		updated  []domain.InventoryItem
		selected int
	}{
		{"last selected row disappears", []domain.InventoryItem{ore}, -1},
		{"slot reused by another item", []domain.InventoryItem{ore, replacement}, -1},
		{"list becomes empty", nil, -1},
		{"selected stack moves up", []domain.InventoryItem{gem}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newGameModel(Repositories{}, w, nil, Identity{}, &domain.Character{ID: 1},
				&domain.Inventory{Items: []domain.InventoryItem{ore, gem}})
			defer m.cancel()
			m.phase = phasePlaying
			m.openShop(&npc.Definition{Name: "Merchant"})
			press := func(key tea.Key) tea.Cmd {
				_, cmd := m.Update(tea.KeyPressMsg(key))
				return cmd
			}
			press(tea.Key{Code: tea.KeyTab})
			press(tea.Key{Code: tea.KeyDown})
			m.Update(inventoryReloadedMsg{inventory: &domain.Inventory{Items: tc.updated}})
			if selected := m.shopView().Selected; selected != tc.selected {
				t.Fatalf("highlighted row = %d, want %d", selected, tc.selected)
			}
			cmd := press(tea.Key{Code: tea.KeySpace})
			wantSale := tc.selected >= 0
			if (cmd != nil) != wantSale || m.shop.inFlight != wantSale {
				t.Fatalf("trade after refresh: command=%t, in flight=%t, want %t", cmd != nil, m.shop.inFlight, wantSale)
			}
			if !wantSale && len(tc.updated) > 0 {
				press(tea.Key{Code: tea.KeyDown})
				if m.shopView().Selected != 0 || press(tea.Key{Code: 'e', Text: "e"}) == nil {
					t.Fatal("could not select and sell a remaining stack")
				}
			}
		})
	}
}

func TestSuccessfulShopTradesAddEvents(t *testing.T) {
	model := newGameModel(
		Repositories{}, nil, nil, Identity{},
		&domain.Character{ID: 1, Gold: 100},
		&domain.Inventory{CharacterID: 1},
	)
	inventory := &domain.Inventory{CharacterID: 1}

	_, command := model.updateShopTrade(shopTradeMsg{
		result: repository.TradeResult{
			Inventory: inventory, Gold: 90,
		},
		itemName: "Health Potion",
		buying:   true,
	})
	if command == nil {
		t.Fatal("purchase event did not get an expiry command")
	}
	events := model.eventFeed.views()
	if len(events) != 1 ||
		events[0].Kind != world.EventTrade ||
		events[0].Message != "Bought Health Potion" {
		t.Fatalf("purchase events = %#v", events)
	}

	model.shop.tab = shopTabSell
	_, command = model.updateShopTrade(shopTradeMsg{
		result: repository.TradeResult{
			Inventory: inventory, Gold: 95,
		},
		itemName: "Health Potion",
	})
	if command == nil {
		t.Fatal("sale event did not get an expiry command")
	}
	events = model.eventFeed.views()
	if len(events) != 2 ||
		events[1].Kind != world.EventTrade ||
		events[1].Message != "Sold Health Potion" {
		t.Fatalf("sale events = %#v", events)
	}
}
