package ui

import (
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"sshrpg/src/domain"
	"sshrpg/src/item"
	npcconfig "sshrpg/src/npc"
	"sshrpg/src/repository"
	"sshrpg/src/world"
)

type shopTab uint8

const (
	shopTabBuy shopTab = iota
	shopTabSell
)

type shopState struct {
	npc      *npcconfig.Definition
	tab      shopTab
	buyIndex int
	sellSlot int
	sellKey  string
	inFlight bool
	message  string
}

type shopSellEntry struct {
	Item      domain.InventoryItem
	Name      string
	SellPrice int
	Equipped  bool
}

type shopBuyEntry struct {
	Name     string
	BuyPrice int
}

type ShopView struct {
	NPCName  string
	Tab      shopTab
	Selected int
	Gold     int
	Stock    []shopBuyEntry
	Sell     []shopSellEntry
	Message  string
	InFlight bool
}

type shopTradeMsg struct {
	itemName string
	buying   bool
	err      error
}

func (s *shopState) open(npc *npcconfig.Definition) {
	s.npc = npc
	s.tab = shopTabBuy
	s.buyIndex = 0
	s.inFlight = false
	s.message = ""
}

func (s *shopState) close() {
	*s = shopState{}
}

func (s *shopState) sellEntries(
	inventory *domain.Inventory,
	definitions *item.Items,
) []shopSellEntry {
	if s.npc == nil || inventory == nil || definitions == nil {
		return nil
	}
	entries := make([]shopSellEntry, 0, len(inventory.Items))
	for _, inventoryItem := range inventory.Items {
		definition, ok := definitions.Item(inventoryItem.ItemKey)
		if !ok || definition.SellPrice < 1 {
			continue
		}
		entries = append(entries, shopSellEntry{
			Item: inventoryItem, Name: definition.Name,
			SellPrice: definition.SellPrice,
			Equipped:  inventory.IsEquipped(inventoryItem.Slot),
		})
	}
	return entries
}

// A refresh can move a stack to another row or reuse its slot for a different item.
func (s *shopState) sellIndex(entries []shopSellEntry) int {
	for i, entry := range entries {
		if entry.Item.Slot == s.sellSlot && entry.Item.ItemKey == s.sellKey {
			return i
		}
	}
	return -1
}

func (s *shopState) selectSell(entry shopSellEntry) {
	s.sellSlot, s.sellKey = entry.Item.Slot, entry.Item.ItemKey
}

func (s *shopState) view(
	character *domain.Character,
	inventory *domain.Inventory,
	definitions *item.Items,
) ShopView {
	if s.npc == nil {
		return ShopView{}
	}
	gold := 0
	if character != nil {
		gold = character.Gold
	}
	stock := make([]shopBuyEntry, 0, len(s.npc.Stock))
	for _, configured := range s.npc.Stock {
		stock = append(stock, shopBuyEntry{
			Name: configured.Item.Name, BuyPrice: configured.BuyPrice,
		})
	}
	sell := s.sellEntries(inventory, definitions)
	selected := s.buyIndex
	if s.tab == shopTabSell {
		selected = s.sellIndex(sell)
	}
	return ShopView{
		NPCName: s.npc.Name, Tab: s.tab, Selected: selected, Gold: gold,
		Stock: stock, Sell: sell,
		Message: s.message, InFlight: s.inFlight,
	}
}

func (m *gameModel) openShop(npc *npcconfig.Definition) (tea.Model, tea.Cmd) {
	m.shop.open(npc)
	m.mode = inputModeShop
	m.movement.stop()
	return m, nil
}

func (m *gameModel) shopSellEntries() []shopSellEntry {
	if m.world == nil {
		return nil
	}
	return m.shop.sellEntries(m.inventory, m.world.Items())
}

func (m *gameModel) shopView() ShopView {
	var definitions *item.Items
	if m.world != nil {
		definitions = m.world.Items()
	}
	return m.shop.view(m.character, m.inventory, definitions)
}

func (m *gameModel) updateShopInput(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := strings.ToLower(msg.String())
	if key == "esc" {
		m.shop.close()
		m.mode = inputModeGame
		return m, nil
	}
	if m.shop.inFlight {
		return m, nil
	}
	if key == "tab" {
		if m.shop.tab == shopTabBuy {
			m.shop.tab = shopTabSell
			m.shop.sellKey = ""
			if entries := m.shopSellEntries(); len(entries) > 0 {
				m.shop.selectSell(entries[0])
			}
		} else {
			m.shop.tab = shopTabBuy
			m.shop.buyIndex = 0
		}
		m.shop.message = ""
		return m, nil
	}
	var sell []shopSellEntry
	index := m.shop.buyIndex
	count := len(m.shop.npc.Stock)
	if m.shop.tab == shopTabSell {
		sell = m.shopSellEntries()
		count, index = len(sell), m.shop.sellIndex(sell)
	}
	switch key {
	case "up", "w", "down", "s":
		if count == 0 {
			return m, nil
		}
		if key == "up" || key == "w" {
			index = (max(index, 0) + count - 1) % count
		} else {
			index = (index + 1) % count
		}
		if m.shop.tab == shopTabSell {
			m.shop.selectSell(sell[index])
		} else {
			m.shop.buyIndex = index
		}
		m.shop.message = ""
	case "e", "space":
		if index < 0 || index >= count {
			if count > 0 {
				m.shop.message = "Selection changed. Select an item to trade."
			}
			return m, nil
		}
		m.shop.inFlight = true
		m.shop.message = ""
		if m.shop.tab == shopTabBuy {
			return m, m.buyShopItem(m.shop.npc.Stock[index])
		}
		return m, m.sellShopItem(sell[index])
	}
	return m, nil
}

func (m *gameModel) buyShopItem(stock npcconfig.ShopItem) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.databaseContext()
		defer cancel()
		result, err := m.repositories.Shops.BuyItem(
			ctx, m.character.ID,
			stock.Item.ID, stock.Item.MaxStack, stock.BuyPrice,
		)
		if err == nil {
			m.world.PublishEconomy(m.character.ID, result)
		}
		return shopTradeMsg{
			itemName: stock.Item.Name, buying: true, err: err,
		}
	}
}

func (m *gameModel) sellShopItem(entry shopSellEntry) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.databaseContext()
		defer cancel()
		result, err := m.repositories.Shops.SellItem(
			ctx, m.character.ID,
			entry.Item.Slot, entry.Item.ItemKey, entry.SellPrice,
		)
		if err == nil {
			m.world.PublishEconomy(m.character.ID, result)
		}
		return shopTradeMsg{itemName: entry.Name, err: err}
	}
}

func (m *gameModel) updateShopTrade(msg shopTradeMsg) (tea.Model, tea.Cmd) {
	m.shop.inFlight = false
	if msg.err != nil {
		if errors.Is(msg.err, repository.ErrInsufficientGold) {
			m.shop.message = "Not enough gold."
		} else if errors.Is(msg.err, repository.ErrItemNotOwned) {
			m.shop.message = "That item is no longer available."
		} else if errors.Is(msg.err, repository.ErrItemEquipped) {
			m.shop.message = "Unequip that item before selling it."
		} else {
			m.shop.message = "The trade could not be completed."
			m.log.Error("shop trade", "character_id", m.character.ID, "error", msg.err)
		}
		return m, nil
	}
	eventMessage := "Sold " + msg.itemName
	if msg.buying {
		m.shop.message = "Bought " + msg.itemName + "."
		eventMessage = "Bought " + msg.itemName
	} else {
		m.shop.message = "Sold " + msg.itemName + "."
	}
	return m, m.addEvent(EventView{
		Kind: world.EventTrade, Message: eventMessage,
	})
}

type ShopRenderer struct{}

func (ShopRenderer) RenderOver(game string, width, height int, view ShopView) string {
	tab := "BUY"
	rows := make([]string, 0, len(view.Stock))
	if view.Tab == shopTabSell {
		tab = "SELL"
		for index, entry := range view.Sell {
			name := entry.Name
			if entry.Equipped {
				name += " [equipped]"
			}
			rows = append(rows, shopRow(
				index == view.Selected,
				fmt.Sprintf("%s ×%d", name, entry.Item.Quantity),
				entry.SellPrice,
			))
		}
	} else {
		for index, stock := range view.Stock {
			rows = append(rows, shopRow(
				index == view.Selected, stock.Name, stock.BuyPrice,
			))
		}
	}
	if len(rows) == 0 {
		rows = append(rows, mutedStyle.Render("Nothing available."))
	}
	status := view.Message
	if view.InFlight {
		status = "Trading…"
	}
	body := []string{
		shopTitleStyle.Render(view.NPCName + "'s Shop"),
		fmt.Sprintf("[%s]  Gold: %d", tab, view.Gold),
		"",
		lipgloss.JoinVertical(lipgloss.Left, rows...),
		"",
		mutedStyle.Render("Tab: buy/sell • ↑/↓: select"),
		mutedStyle.Render("E/Space: trade • Esc: close"),
	}
	if status != "" {
		body = append(body, "", shopStatusStyle.Render(status))
	}
	window := shopWindowStyle.Render(lipgloss.JoinVertical(lipgloss.Left, body...))
	windowWidth, windowHeight := lipgloss.Size(window)
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(game).X(0).Y(0).Z(0),
		lipgloss.NewLayer(window).
			X(max((width-windowWidth)/2, 0)).
			Y(max((height-windowHeight)/2, 0)).
			Z(1),
	).Render()
}

func shopRow(selected bool, name string, price int) string {
	prefix := "  "
	if selected {
		prefix = "> "
	}
	return fmt.Sprintf("%s%-24s %3d gold", prefix, name, price)
}

var (
	shopTitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FBBF24"))
	shopWindowStyle = lipgloss.NewStyle().
			Width(46).
			Padding(1, 2).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#D97706"))
	shopStatusStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FDE68A"))
)
