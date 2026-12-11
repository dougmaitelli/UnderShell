package world

import (
	"errors"
	"time"

	"sshrpg/src/domain"
	"sshrpg/src/item"
)

var ErrPlayerNotOnline = errors.New("player is not online")

type activePlayer struct {
	Player
	save     *characterSave
	nameKey  string
	token    string
	updates  chan Snapshot
	events   chan Event
	chats    chan ChatMessage
	kicked   chan string
	nextMove time.Time

	economy         chan *domain.Economy
	economyRevision int64
}

type playerSystem struct {
	areas     *Areas
	items     *item.Items
	live      map[int64]*activePlayer
	byNameKey map[string]*activePlayer
}

func (s *playerSystem) activeAreas() map[string]bool {
	areas := make(map[string]bool, len(s.live))
	for _, player := range s.live {
		areas[player.AreaID] = true
	}
	return areas
}

func (s *playerSystem) join(
	player Player,
	save *characterSave,
	state *domain.Economy,
	chatHistory []ChatMessage,
	snapshot func(string) Snapshot,
) Session {
	changedAreas := map[string]bool{player.AreaID: true}
	if previous := s.live[player.ID]; previous != nil {
		changedAreas[previous.AreaID] = true
		s.remove(previous, "This character connected from another session.")
	}
	if save != nil {
		save.restore(&player)
	}
	active := &activePlayer{
		Player:          player,
		nameKey:         domain.CharacterNameKey(player.Name),
		save:            save,
		token:           newToken(),
		updates:         make(chan Snapshot, 1),
		events:          make(chan Event, 32),
		chats:           make(chan ChatMessage, 32),
		kicked:          make(chan string, 1),
		economy:         make(chan *domain.Economy, 1),
		economyRevision: -1, // Unseeded JoinContext; revision zero is valid.
	}
	if state != nil {
		active.applyEconomy(state, s.items)
	}
	s.place(&active.Player)
	changedAreas[active.AreaID] = true
	active.record() // Persist spawn corrections even if the player never moves.
	s.live[active.ID] = active
	s.byNameKey[active.nameKey] = active
	for _, message := range chatHistory {
		active.chats <- message
	}
	s.broadcastAreas(snapshot, changedAreas)
	return Session{
		Token: active.token, Updates: active.updates, Events: active.events,
		Chats: active.chats, Kicked: active.kicked, Economy: active.economy,
	}
}

func (s *playerSystem) authenticated(id int64, token string) *activePlayer {
	player := s.live[id]
	if player == nil || player.token != token {
		return nil
	}
	return player
}

func (s *playerSystem) byName(name string) *activePlayer {
	return s.byNameKey[domain.CharacterNameKey(name)]
}

func (s *playerSystem) move(
	id int64,
	token string,
	dx, dy int,
	now time.Time,
	broadcast func(),
) Player {
	player := s.authenticated(id, token)
	if player == nil {
		return Player{}
	}
	if (dx == 0 && dy == 0) ||
		abs(dx) > 1 || abs(dy) > 1 ||
		now.Before(player.nextMove) {
		return player.Player
	}
	player.nextMove = now.Add(playerMovementInterval(dx, dy))
	previousAreaID, previousX, previousY := player.AreaID, player.X, player.Y
	s.moveActive(player, dx, dy)
	if player.AreaID != previousAreaID ||
		player.X != previousX ||
		player.Y != previousY {
		player.record()
		broadcast()
	}
	return player.Player
}

func playerMovementInterval(_, dy int) time.Duration {
	if dy != 0 {
		return verticalMoveInterval
	}
	return horizontalMoveInterval
}

func (s *playerSystem) leave(id int64, token string) bool {
	player := s.authenticated(id, token)
	if player == nil {
		return false
	}
	s.remove(player, "")
	return true
}

func (s *playerSystem) kick(id int64, reason string) (Player, error) {
	player := s.live[id]
	if player == nil {
		return Player{}, ErrPlayerNotOnline
	}
	s.remove(player, reason)
	return player.Player, nil
}

func (s *playerSystem) remove(player *activePlayer, reason string) {
	delete(s.live, player.ID)
	delete(s.byNameKey, player.nameKey)
	closePlayer(player, reason)
}

func (s *playerSystem) place(player *Player) {
	expectedMaxHealth := playerMaxHealth +
		(player.Vitality+player.EquipmentStats.Vitality)*vitalityHealthPerRank
	if player.MaxHealth < 1 {
		player.Health = expectedMaxHealth
		player.MaxHealth = expectedMaxHealth
	}
	if player.Level < 1 {
		player.Level = 1
	} else if player.Level == domain.MaxCharacterLevel {
		player.Experience = 0
	}
	area, ok := s.areas.Area(player.AreaID)
	if !ok {
		area, spawn := s.areas.DefaultSpawn()
		player.AreaID = area.ID
		player.X, player.Y = spawn.X, spawn.Y
		return
	}
	if !area.Walkable(Point{X: player.X, Y: player.Y}) {
		player.X, player.Y = area.Spawn.X, area.Spawn.Y
	}
}

func (s *playerSystem) moveActive(player *activePlayer, dx, dy int) {
	area, ok := s.areas.Area(player.AreaID)
	if !ok {
		s.place(&player.Player)
		return
	}
	target := Point{X: player.X + dx, Y: player.Y + dy}
	if !area.Walkable(target) {
		return
	}
	if _, occupied := area.NPCAt(target); occupied {
		return
	}
	player.X, player.Y = target.X, target.Y
	if waypoint, ok := area.Waypoint(target); ok {
		player.AreaID = waypoint.Destination.ID
		player.X, player.Y = waypoint.DestinationX, waypoint.DestinationY
	}
}

func (s *playerSystem) respawn(player *activePlayer) {
	spawnArea, spawn := s.areas.DefaultSpawn()
	player.respawn(spawnArea.ID, spawn)
	player.record()
}

func (p *activePlayer) respawn(areaID string, spawn Point) {
	p.AreaID = areaID
	p.X, p.Y = spawn.X, spawn.Y
	p.MaxHealth = playerMaxHealth +
		(p.Vitality+p.EquipmentStats.Vitality)*vitalityHealthPerRank
	p.Health = p.MaxHealth
}

func (p *activePlayer) setEquipmentStats(stats item.EquipmentStats) bool {
	maxHealth := playerMaxHealth + (p.Vitality+stats.Vitality)*vitalityHealthPerRank
	if p.EquipmentStats == stats && p.MaxHealth == maxHealth {
		return false
	}
	p.EquipmentStats = stats
	if maxHealth > p.MaxHealth {
		p.Health += maxHealth - p.MaxHealth
	}
	p.MaxHealth = maxHealth
	p.Health = min(p.Health, maxHealth)
	return true
}

func (s *playerSystem) snapshot(areaID string, enemies map[uint64]*Enemy, drops []*GroundItem) Snapshot {
	area, _ := s.areas.Area(areaID)
	snapshot := Snapshot{
		Area: area, Players: make([]Player, 0, len(s.live)),
		Drops: make([]GroundItem, len(drops)),
	}
	for _, player := range s.live {
		if player.AreaID == areaID {
			snapshot.Players = append(snapshot.Players, player.Player)
		}
	}
	for _, enemy := range enemies {
		if enemy.AreaID == areaID {
			snapshot.Enemies = append(snapshot.Enemies, *enemy)
		}
	}
	for i, drop := range drops {
		snapshot.Drops[i] = *drop
	}
	return snapshot
}

func (s *playerSystem) broadcastArea(
	snapshot func(string) Snapshot,
	areaID string,
) {
	s.broadcastAreas(snapshot, map[string]bool{areaID: true})
}

func (s *playerSystem) broadcastAreas(
	snapshot func(string) Snapshot,
	areaIDs map[string]bool,
) {
	snapshots := make(map[string]Snapshot)
	for _, recipient := range s.live {
		if !areaIDs[recipient.AreaID] {
			continue
		}
		next, ok := snapshots[recipient.AreaID]
		if !ok {
			next = snapshot(recipient.AreaID)
			snapshots[recipient.AreaID] = next
		}
		select {
		case <-recipient.updates:
		default:
		}
		select {
		case recipient.updates <- next:
		default:
		}
	}
}

func (s *playerSystem) closeAll() {
	for _, player := range s.live {
		s.remove(player, "")
	}
}

func closePlayer(player *activePlayer, reason string) {
	if player.save != nil {
		player.save.release()
	}
	if reason != "" {
		player.kicked <- reason
	}
	close(player.kicked)
	close(player.updates)
	close(player.events)
	close(player.chats)
	close(player.economy)
}

func sendEvent(player *activePlayer, event Event) {
	select {
	case player.events <- event:
	default:
		// Keep the world loop responsive if a client stops consuming events.
	}
}
