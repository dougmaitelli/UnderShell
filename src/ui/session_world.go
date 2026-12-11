package ui

import (
	"context"
	"sync"

	tea "charm.land/bubbletea/v2"

	"sshrpg/src/npc"
	"sshrpg/src/world"
)

type worldConnection struct {
	session  world.Session
	joinErr  error
	snapshot world.Snapshot

	// joinMu orders admission and teardown, independently of Tea message delivery.
	joinMu      sync.Mutex
	joinedID    int64
	joinedToken string
}

func (c *worldConnection) admit(
	parent context.Context, player world.Player,
	admit func(context.Context, world.Player) (world.Session, error),
) worldJoinedMsg {
	c.joinMu.Lock()
	defer c.joinMu.Unlock()
	if err := parent.Err(); err != nil {
		return worldJoinedMsg{err: err}
	}
	ctx, cancel := context.WithTimeout(parent, databaseOperationTimeout)
	defer cancel()
	session, err := admit(ctx, player)
	if err == nil {
		c.joinedID, c.joinedToken = player.ID, session.Token
	}
	return worldJoinedMsg{session: session, err: err}
}

func (m *gameModel) updateWorldJoined(msg worldJoinedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.connection.joinErr = msg.err
		return m, tea.Quit
	}
	m.connection.session = msg.session
	m.phase = phasePlaying
	return m, tea.Batch(
		waitForSnapshot(msg.session.Updates),
		waitForWorldEvent(msg.session.Events),
		waitForChatMessage(msg.session.Chats),
		waitForKick(msg.session.Kicked),
	)
}

func (m *gameModel) updateWorldEvent(msg worldEventMsg) (tea.Model, tea.Cmd) {
	if !msg.ok {
		m.reuseLastView()
		return m, nil
	}
	expiry := m.addEvent(EventView{Kind: msg.event.Kind, Message: msg.event.Message})
	commands := []tea.Cmd{
		expiry,
		waitForWorldEvent(m.connection.session.Events),
	}
	if msg.event.InventoryChanged {
		commands = append(commands, m.reloadInventory())
	}
	return m, tea.Batch(commands...)
}

func (m *gameModel) updateChatMessage(msg chatMessageMsg) (tea.Model, tea.Cmd) {
	if !msg.ok {
		m.reuseLastView()
		return m, nil
	}
	m.chat.receive(msg.message)
	return m, tea.Batch(
		m.nameShimmer.setNeeded(
			m.connection.snapshot.Players, m.chat.messages,
		),
		waitForChatMessage(m.connection.session.Chats),
	)
}

func (m *gameModel) updateWorldSnapshot(msg worldSnapshotMsg) (tea.Model, tea.Cmd) {
	if !msg.ok {
		m.cancel()
		return m, tea.Quit
	}
	visibleChange := snapshotAffectsView(
		m.connection.snapshot, msg.snapshot,
		m.character, m.width, m.height,
	)
	m.connection.snapshot = msg.snapshot
	commands := []tea.Cmd{waitForSnapshot(m.connection.session.Updates)}
	if shimmer := m.nameShimmer.setNeeded(
		visibleSnapshotPlayers(
			msg.snapshot, m.character, m.width, m.height,
		),
		m.chat.messages,
	); shimmer != nil {
		commands = append(commands, shimmer)
	}
	for _, player := range msg.snapshot.Players {
		if player.ID != m.character.ID {
			continue
		}
		m.character.AreaID = player.AreaID
		m.character.X, m.character.Y = player.X, player.Y
		m.character.Role = player.Role
		m.character.Level = player.Level
		m.character.Experience = player.Experience
		m.character.SkillPoints = player.SkillPoints
		m.character.Attack = player.Attack
		m.character.Defense = player.Defense
		m.character.Vitality = player.Vitality
		break
	}
	if m.mode == inputModeShop {
		nearby := m.nearbyNPC()
		if nearby == nil || nearby.Type != npc.TypeShop ||
			m.shop.npc == nil || nearby.ID != m.shop.npc.ID {
			m.shop.close()
			m.mode = inputModeGame
		}
	}
	if m.mode == inputModeQuestDialogue {
		nearby := m.nearbyNPC()
		if nearby == nil || nearby.Type != npc.TypeQuestGiver ||
			m.quests.dialogue.giver == nil ||
			nearby.ID != m.quests.dialogue.giver.ID {
			m.quests.closeDialogue()
			m.mode = inputModeGame
		}
	}
	if !visibleChange {
		m.reuseLastView()
	}
	return m, tea.Batch(commands...)
}
