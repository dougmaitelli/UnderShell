// Package world manages live multiplayer state.
package world

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"

	"sshrpg/src/domain"
	"sshrpg/src/enemy"
	"sshrpg/src/item"
	"sshrpg/src/npc"
	"sshrpg/src/quest"
)

// Manager is the public facade for the serialized world runtime.
type Manager struct {
	areas     *Areas
	items     *item.Items
	enemies   *enemy.Enemies
	quests    *quest.Quests
	events    chan any
	finished  chan pickupCompletion
	done      chan struct{}
	closeOnce sync.Once
	runtime   sync.WaitGroup
	saves     *checkpointQueue
	closeErr  error
}

var ErrWorldClosed = errors.New("world is closed")

func New(
	areas *Areas,
	items *item.Items,
	enemies *enemy.Enemies,
	quests *quest.Quests,
) *Manager {
	return NewPersistent(areas, items, enemies, quests, nil)
}

func NewPersistent(
	areas *Areas, items *item.Items, enemies *enemy.Enemies, quests *quest.Quests,
	store CheckpointStore,
) *Manager {
	m := &Manager{
		areas: areas, items: items, enemies: enemies, quests: quests,
		events: make(chan any), done: make(chan struct{}),
		finished: make(chan pickupCompletion),
	}
	if store != nil {
		m.saves = newCheckpointQueue(store)
	}
	m.runtime.Go(m.run)
	return m
}

func (m *Manager) Items() *item.Items { return m.items }

func (m *Manager) Enemies() *enemy.Enemies { return m.enemies }

func (m *Manager) Quests() *quest.Quests { return m.quests }

func (m *Manager) NPC(id string) (*npc.Definition, *Area, bool) {
	return m.areas.NPC(id)
}

func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		close(m.done)
		m.runtime.Wait() // No further world mutations can enqueue a save.
		if m.saves != nil {
			m.closeErr = m.saves.close()
		}
	})
	return m.closeErr
}

// FlushCharacter waits for writes accepted so far; cancelling the wait does
// not cancel persistence. Later movement cannot delay this caller indefinitely.
func (m *Manager) FlushCharacter(ctx context.Context, id int64) error {
	if m.saves == nil {
		return nil
	}
	return m.saves.flush(ctx, id)
}

func request[T any](m *Manager, build func(chan T) any) (T, bool) {
	select {
	case <-m.done:
		var zero T
		return zero, false
	default:
	}
	reply := make(chan T, 1)
	select {
	case m.events <- build(reply):
	case <-m.done:
		var zero T
		return zero, false
	}
	select {
	case result := <-reply:
		return result, true
	case <-m.done:
		var zero T
		return zero, false
	}
}

func (m *Manager) JoinContext(ctx context.Context, player Player) (Session, error) {
	var save *characterSave
	if m.saves != nil {
		var err error
		save, err = m.saves.acquire(ctx, player.ID)
		if err != nil {
			return Session{}, err
		}
	} else if player.Level > domain.MaxCharacterLevel {
		return Session{}, fmt.Errorf("character %d level %d exceeds maximum %d", player.ID, player.Level, domain.MaxCharacterLevel)
	}
	reply := make(chan Session, 1)
	select {
	case m.events <- joinRequest{player: player, save: save, reply: reply}:
		// The world now owns the pin and releases it when membership ends.
		return <-reply, nil
	case <-ctx.Done():
		if save != nil {
			save.release()
		}
		return Session{}, ctx.Err()
	case <-m.done:
		if save != nil {
			save.release()
		}
		return Session{}, ErrWorldClosed
	}
}

func (m *Manager) Move(id int64, token string, dx, dy int) Player {
	result, _ := request(m, func(reply chan Player) any {
		return moveRequest{id: id, token: token, dx: dx, dy: dy, reply: reply}
	})
	return result
}

func (m *Manager) Attack(id int64, token string) AttackResult {
	result, _ := request(m, func(reply chan AttackResult) any {
		return attackRequest{id: id, token: token, reply: reply}
	})
	return result
}

// Pickup exclusively claims a nearby drop and calls store outside the world
// actor. Store must return nil only after committing the item, and an error
// only if it did not commit. Close waits for accepted pickups, so store must
// finish without waiting for Close. A miss does not call store.
func (m *Manager) Pickup(id int64, token string, store func(PickupItem) error) error {
	select {
	case <-m.done:
		return ErrWorldClosed
	default:
	}
	reply := make(chan *GroundItem, 1)
	select {
	case m.events <- pickupRequest{id: id, token: token, reply: reply}:
		// Once accepted, settle the claim even if shutdown starts.
	case <-m.done:
		return ErrWorldClosed
	}
	drop := <-reply
	if drop == nil {
		return nil
	}
	stored := false
	defer func() {
		if stored {
			m.finished <- pickupCompletion{}
			return
		}
		// Restore the actor's original, never data supplied by store.
		done := make(chan struct{})
		m.finished <- pickupCompletion{restore: drop, done: done}
		<-done
	}()
	err := store(PickupItem{ItemKey: drop.Item.ID, Name: drop.Item.Name, MaxStack: drop.Item.MaxStack})
	stored = err == nil
	return err
}

func (m *Manager) UseConsumable(
	id int64,
	token string,
	itemID string,
) ConsumableResult {
	if m.items == nil {
		return ConsumableResult{}
	}
	definition, ok := m.items.Item(itemID)
	if !ok || definition.Type != item.TypeConsumable {
		return ConsumableResult{}
	}
	result, _ := request(m, func(reply chan ConsumableResult) any {
		return useConsumableRequest{id: id, token: token, definition: definition, reply: reply}
	})
	return result
}

func (m *Manager) UpdateEquipment(
	id int64,
	token string,
	stats item.EquipmentStats,
) Player {
	result, _ := request(m, func(reply chan Player) any {
		return updateEquipmentRequest{id: id, token: token, stats: stats, reply: reply}
	})
	return result
}

func (m *Manager) SpendSkillPoint(id int64, token, skill string) Player {
	result, _ := request(m, func(reply chan Player) any {
		return spendSkillRequest{id: id, token: token, skill: skill, reply: reply}
	})
	return result
}

func (m *Manager) Chat(id int64, token, message string) bool {
	result, _ := request(m, func(reply chan bool) any {
		return chatRequest{id: id, token: token, message: message, reply: reply}
	})
	return result
}

func (m *Manager) ServerMessage(message string) bool {
	result, _ := request(m, func(reply chan bool) any {
		return serverChatRequest{message: message, reply: reply}
	})
	return result
}

func (m *Manager) AuthenticatedRole(
	id int64,
	token string,
) (domain.CharacterRole, bool) {
	result, open := request(m, func(reply chan adminAuthorizeResult) any {
		return adminAuthorizeRequest{id: id, token: token, reply: reply}
	})
	if !open {
		return "", false
	}
	return result.role, result.ok
}

func (m *Manager) FindOnlinePlayer(name string) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminFindPlayerRequest{name: name, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) FindOnlinePlayerByID(id int64) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminFindPlayerByIDRequest{id: id, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) GrantExperience(name string, amount int64) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminGrantExperienceRequest{name: name, amount: amount, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) GrantLevels(name string, amount int) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminGrantLevelsRequest{name: name, amount: amount, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) TeleportToArea(name, area string) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminTeleportAreaRequest{name: name, area: area, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) TeleportToPlayer(name, destination string) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminTeleportPlayerRequest{name: name, destination: destination, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) NotifyPlayer(id int64, message string, inventoryChanged bool) bool {
	result, _ := request(m, func(reply chan bool) any {
		return adminNotifyRequest{id: id, message: message, inventoryChanged: inventoryChanged, reply: reply}
	})
	return result
}

func (m *Manager) SetPlayerRole(
	id int64,
	role domain.CharacterRole,
) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminSetRoleRequest{id: id, role: role, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) KickPlayer(id int64, reason string) (Player, error) {
	result, open := request(m, func(reply chan adminPlayerResult) any {
		return adminKickRequest{id: id, reason: reason, reply: reply}
	})
	if !open {
		return Player{}, ErrWorldClosed
	}
	return result.player, result.err
}

func (m *Manager) Leave(id int64, token string) error {
	left, _ := request(m, func(reply chan bool) any {
		return leaveRequest{id: id, token: token, reply: reply}
	})
	if !left {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
	defer cancel()
	return m.FlushCharacter(ctx, id)
}

// DefeatEnemy removes a live enemy. Its owning spawn begins its respawn timer.
func (m *Manager) DefeatEnemy(id uint64) bool {
	result, _ := request(m, func(reply chan bool) any {
		return defeatEnemyRequest{id: id, reply: reply}
	})
	return result
}

func (m *Manager) run() {
	newRuntimeState(m).run(m.events, m.finished, m.done)
}

func newToken() string {
	var value [16]byte
	_, _ = rand.Read(value[:])
	return hex.EncodeToString(value[:])
}
