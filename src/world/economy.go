package world

import (
	"context"

	"sshrpg/src/domain"
	"sshrpg/src/item"
)

// JoinEconomy loads committed state outside the actor and seeds the private
// stream before exposing membership. A publish preceding the load is already
// visible to it; a publish racing the load waits until admission is complete.
func (m *Manager) JoinEconomy(ctx context.Context, player Player, load func(context.Context, int64) (*domain.Economy, error)) (Session, error) {
	gate, err := m.lockEconomy(ctx, player.ID)
	if err != nil {
		return Session{}, err
	}
	defer func() { <-gate }()
	state, err := load(ctx, player.ID)
	if err != nil {
		return Session{}, err
	}
	return m.join(ctx, player, state)
}

// PublishEconomy routes an immutable, committed snapshot to the character's
// current session, not necessarily the one that initiated the transaction.
func (m *Manager) PublishEconomy(id int64, state *domain.Economy) {
	gate, err := m.lockEconomy(context.Background(), id)
	if err != nil {
		return
	}
	defer func() { <-gate }()
	request(m, func(reply chan struct{}) any {
		return publishEconomyRequest{id: id, state: state, reply: reply}
	})
}

func (m *Manager) lockEconomy(ctx context.Context, id int64) (chan struct{}, error) {
	gate := m.economyGates[uint64(id)%uint64(len(m.economyGates))]
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.done:
		return nil, ErrWorldClosed
	case gate <- struct{}{}:
	}
	// If both cases were ready, don't start a load for a closed connection.
	select {
	case <-ctx.Done():
		<-gate
		return nil, ctx.Err()
	case <-m.done:
		<-gate
		return nil, ErrWorldClosed
	default:
		return gate, nil
	}
}

// applyEconomy is actor-only. Economic data never enters an area snapshot;
// only a change in public combat stats needs an area broadcast.
func (p *activePlayer) applyEconomy(state *domain.Economy, items *item.Items) bool {
	if state.Revision <= p.economyRevision {
		return false
	}
	p.economyRevision = state.Revision
	changed := p.setEquipmentStats(equipmentStats(state.Inventory, items))
	select {
	case <-p.economy:
	default:
	}
	p.economy <- state // Single producer, one buffer slot now available.
	return changed
}

func equipmentStats(inventory *domain.Inventory, items *item.Items) (stats item.EquipmentStats) {
	if items == nil || inventory == nil || len(inventory.Equipment) == 0 {
		return stats
	}
	for _, owned := range inventory.Items {
		if !inventory.IsEquipped(owned.Slot) {
			continue
		}
		definition, ok := items.Item(owned.ItemKey)
		if !ok || definition.Type != item.TypeEquipment {
			continue
		}
		stats.Attack += definition.Stats.Attack
		stats.Defense += definition.Stats.Defense
		stats.Vitality += definition.Stats.Vitality
	}
	return stats
}
