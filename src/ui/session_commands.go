package ui

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"

	"sshrpg/src/repository"
	"sshrpg/src/world"
)

func (m *gameModel) createCharacter(name string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.databaseContext()
		defer cancel()
		char, err := m.repositories.Characters.Create(
			ctx,
			repository.CreateCharacterParams{
				KeyFingerprint: m.identity.Fingerprint,
				PublicKeyType:  m.identity.KeyType,
				PublicKey:      m.identity.PublicKey,
				Name:           name,
			},
		)
		if err != nil {
			return characterCreatedMsg{err: err}
		}
		inventory, err := m.repositories.Inventories.FindOrCreate(ctx, char.ID)
		return characterCreatedMsg{character: char, inventory: inventory, err: err}
	}
}

func (m *gameModel) joinWorld() tea.Cmd {
	player := world.Player{
		ID: m.character.ID, Name: m.character.Name,
		EquipmentStats: m.equipmentStats(m.inventory),
	}
	ctx, conn, admit := m.ctx, &m.connection, m.admin.Admit
	return func() tea.Msg {
		return conn.admit(ctx, player, admit)
	}
}

func (m *gameModel) movePlayer(dx, dy int) tea.Cmd {
	areaID, x, y := m.character.AreaID, m.character.X, m.character.Y
	return func() tea.Msg {
		player := m.world.Move(
			m.character.ID, m.connection.session.Token, dx, dy,
		)
		return playerMovedMsg{
			moved: player.ID != 0 &&
				(player.AreaID != areaID || player.X != x || player.Y != y),
		}
	}
}

func (m *gameModel) attack() tea.Cmd {
	return func() tea.Msg {
		return attackResultMsg{result: m.world.Attack(m.character.ID, m.connection.session.Token)}
	}
}

func (m *gameModel) pickup() tea.Cmd {
	id, token := m.character.ID, m.connection.session.Token
	inventories := m.repositories.Inventories
	return func() tea.Msg {
		var msg pickupResultMsg
		var receipt string
		msg.err = m.world.Pickup(id, token, func(item world.PickupItem) error {
			ctx, cancel := m.databaseContext()
			defer cancel()
			var err error
			receipt = item.Receipt
			msg.itemName = item.Name
			msg.inventory, err = inventories.StorePickup(ctx, id, receipt, item.ItemKey, item.MaxStack)
			return err
		}, func(receipt string) (bool, error) {
			// Resolution belongs to the world claim, not the terminal that started it.
			ctx, cancel := context.WithTimeout(context.Background(), databaseOperationTimeout)
			defer cancel()
			return inventories.ResolvePickup(ctx, receipt)
		})
		if msg.err != nil && m.log != nil {
			m.log.Error("store picked up item", "character_id", id, "receipt", receipt, "error", msg.err)
		}
		return msg
	}
}

func (m *gameModel) spendSkill(key string) tea.Cmd {
	skills := map[string]string{"1": "attack", "2": "defense", "3": "vitality"}
	skill := skills[key]
	return func() tea.Msg {
		m.world.SpendSkillPoint(m.character.ID, m.connection.session.Token, skill)
		return skillSpentMsg{}
	}
}

func (m *gameModel) sendChat(message string) tea.Cmd {
	return func() tea.Msg {
		return chatSentMsg{ok: m.world.Chat(
			m.character.ID, m.connection.session.Token, message,
		)}
	}
}

func (m *gameModel) executeAdminCommand(message string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.databaseContext()
		defer cancel()
		if m.admin == nil {
			return adminCommandMsg{err: errors.New("admin commands are unavailable")}
		}
		result, err := m.admin.ExecuteChat(
			ctx,
			m.character.ID,
			m.connection.session.Token,
			m.character.Name,
			message,
		)
		return adminCommandMsg{message: result, err: err}
	}
}

func (m *gameModel) reloadInventory() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.databaseContext()
		defer cancel()
		inventory, err := m.repositories.Inventories.FindOrCreate(
			ctx, m.character.ID,
		)
		return inventoryReloadedMsg{inventory: inventory, err: err}
	}
}

func waitForSnapshot(updates <-chan world.Snapshot) tea.Cmd {
	return func() tea.Msg {
		snapshot, ok := <-updates
		return worldSnapshotMsg{snapshot: snapshot, ok: ok}
	}
}

func waitForKick(kicked <-chan string) tea.Cmd {
	return func() tea.Msg {
		reason, ok := <-kicked
		return worldKickedMsg{reason: reason, ok: ok}
	}
}

func waitForWorldEvent(events <-chan world.Event) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-events
		return worldEventMsg{event: event, ok: ok}
	}
}

func waitForChatMessage(messages <-chan world.ChatMessage) tea.Cmd {
	return func() tea.Msg {
		message, ok := <-messages
		return chatMessageMsg{message: message, ok: ok}
	}
}

func (m *gameModel) leaveWorld() {
	m.cancel()
	conn := &m.connection
	conn.joinMu.Lock()
	defer conn.joinMu.Unlock()
	if conn.joinedToken != "" {
		if err := m.world.Leave(conn.joinedID, conn.joinedToken); err != nil {
			m.log.Error("leave world", "character_id", conn.joinedID, "error", err)
		}
		conn.joinedToken = ""
	}
}
