package world

import (
	"fmt"
	"time"

	"sshrpg/src/domain"
)

const (
	enemyTickInterval      = 750 * time.Millisecond
	enemyBroadcastInterval = time.Second
)

type runtimeState struct {
	players playerSystem
	enemies enemySystem
	loot    lootSystem
	chat    chatSystem
	combat  combatSystem

	pendingAreas map[string]bool
	claims       int // Removed drops still owned by Pickup or its retry worker.
}

func newRuntimeState(manager *Manager) *runtimeState {
	state := &runtimeState{
		players: playerSystem{
			areas:     manager.areas,
			items:     manager.items,
			live:      make(map[int64]*activePlayer),
			byNameKey: make(map[string]*activePlayer),
		},
		enemies:      newEnemySystem(manager.areas),
		loot:         newLootSystem(),
		chat:         newChatSystem(),
		pendingAreas: make(map[string]bool),
	}
	state.enemies.populate()
	return state
}

func (s *runtimeState) run(events <-chan any, finished <-chan pickupCompletion, done <-chan struct{}) {
	enemyTicker := time.NewTicker(enemyTickInterval)
	defer enemyTicker.Stop()
	broadcastTicker := time.NewTicker(enemyBroadcastInterval)
	defer broadcastTicker.Stop()
	for {
		select {
		case event := <-events:
			s.handle(event)
		case pickup := <-finished:
			s.finishPickup(pickup)
		case now := <-enemyTicker.C:
			s.tick(now)
		case <-broadcastTicker.C:
			if len(s.pendingAreas) > 0 {
				s.broadcastAreas(s.pendingAreas)
			}
		case <-done:
			s.players.closeAll()
			for s.claims > 0 {
				s.finishPickup(<-finished)
			}
			return
		}
	}
}

func (s *runtimeState) tick(now time.Time) {
	for areaID := range s.enemies.tick(&s.players, now) {
		s.pendingAreas[areaID] = true
	}
	for areaID := range s.loot.byArea {
		if s.loot.expireArea(areaID, now) {
			s.pendingAreas[areaID] = true
		}
	}
}

func (s *runtimeState) finishPickup(pickup pickupCompletion) {
	s.claims--
	if drop := pickup.restore; drop != nil {
		s.loot.place(drop, time.Now())
		s.broadcastArea(drop.AreaID)
		close(pickup.done)
	}
}

func (s *runtimeState) handle(event any) {
	switch request := event.(type) {
	case joinRequest:
		// Admission takes effect here, not when the caller sends the request.
		if err := request.ctx.Err(); err != nil {
			request.reply <- joinResult{err: err}
			return
		}
		request.reply <- joinResult{session: s.players.join(request.player, request.save, request.state, s.chat.history, s.snapshot)}
	case moveRequest:
		player := s.players.authenticated(request.id, request.token)
		if player == nil {
			request.reply <- Player{}
			return
		}
		previousAreaID := player.AreaID
		request.reply <- s.players.move(
			request.id, request.token, request.dx, request.dy, time.Now(),
			func() {
				s.broadcastAreas(map[string]bool{
					previousAreaID: true,
					player.AreaID:  true,
				})
			},
		)
	case leaveRequest:
		player := s.players.authenticated(request.id, request.token)
		left := s.players.leave(request.id, request.token)
		if left {
			s.broadcastArea(player.AreaID)
		}
		request.reply <- left
	case defeatEnemyRequest:
		target := s.enemies.enemy(request.id)
		if target == nil {
			request.reply <- false
			return
		}
		areaID := target.AreaID
		s.combat.defeatEnemy(&s.enemies, &s.loot, target)
		s.broadcastArea(areaID)
		request.reply <- true
	case attackRequest:
		player := s.players.authenticated(request.id, request.token)
		if player == nil {
			request.reply <- AttackResult{}
			return
		}
		request.reply <- s.combat.attack(
			&s.players, &s.enemies, &s.loot,
			request.id, request.token,
			func() { s.broadcastArea(player.AreaID) },
		)
	case pickupRequest:
		player := s.players.authenticated(request.id, request.token)
		drop := s.loot.take(player, time.Now())
		if drop != nil {
			s.claims++
			s.broadcastArea(drop.AreaID)
		}
		request.reply <- drop
	case useConsumableRequest:
		player := s.players.authenticated(request.id, request.token)
		if player == nil {
			request.reply <- ConsumableResult{}
			return
		}
		result := player.useConsumable(request.definition)
		if result.Applied {
			s.broadcastArea(player.AreaID)
		}
		request.reply <- result
	case publishEconomyRequest:
		player := s.players.live[request.id]
		if player != nil && player.applyEconomy(request.state, s.players.items) {
			s.broadcastArea(player.AreaID)
		}
		request.reply <- struct{}{}
	case spendSkillRequest:
		player := s.players.authenticated(request.id, request.token)
		if player == nil || !player.spendSkillPoint(request.skill) {
			request.reply <- Player{}
			return
		}
		player.record()
		s.broadcastArea(player.AreaID)
		request.reply <- player.Player
	case chatRequest:
		request.reply <- s.chat.send(
			s.players.authenticated(request.id, request.token), s.players.live, request.message,
		)
	case serverChatRequest:
		request.reply <- s.chat.sendServer(s.players.live, request.message)
	case adminAuthorizeRequest:
		player := s.players.authenticated(request.id, request.token)
		if player == nil {
			request.reply <- adminAuthorizeResult{}
			return
		}
		request.reply <- adminAuthorizeResult{role: player.Role, ok: true}
	case adminFindPlayerRequest:
		request.reply <- onlinePlayerResult(s.players.byName(request.name))
	case adminFindPlayerByIDRequest:
		request.reply <- onlinePlayerResult(s.players.live[request.id])
	case adminGrantExperienceRequest:
		player := s.players.byName(request.name)
		if player == nil {
			request.reply <- adminPlayerResult{err: ErrPlayerNotOnline}
			return
		}
		if player.Level == domain.MaxCharacterLevel {
			request.reply <- adminPlayerResult{err: fmt.Errorf("already at maximum level %d", domain.MaxCharacterLevel)}
			return
		}
		previousLevel := player.Level
		grantExperience(&player.Player, request.amount)
		player.record()
		if player.Level < domain.MaxCharacterLevel {
			sendEvent(player, Event{
				Kind: EventAdmin, Message: fmt.Sprintf("An administrator granted you %d XP", request.amount),
			})
		}
		if player.Level > previousLevel {
			sendEvent(player, Event{
				Kind:    EventProgression,
				Message: fmt.Sprintf("Reached level %d", player.Level),
			})
		}
		s.broadcastArea(player.AreaID)
		request.reply <- adminPlayerResult{player: player.Player}
	case adminGrantLevelsRequest:
		player := s.players.byName(request.name)
		if player == nil {
			request.reply <- adminPlayerResult{err: ErrPlayerNotOnline}
			return
		}
		if request.amount < 1 || request.amount > domain.MaxCharacterLevel-player.Level {
			request.reply <- adminPlayerResult{err: fmt.Errorf("level grant must be positive and cannot exceed level %d", domain.MaxCharacterLevel)}
			return
		}
		player.gainLevels(request.amount)
		player.record()
		sendEvent(player, Event{
			Kind: EventAdmin,
			Message: fmt.Sprintf(
				"An administrator granted you %d level(s)", request.amount,
			),
		})
		s.broadcastArea(player.AreaID)
		request.reply <- adminPlayerResult{player: player.Player}
	case adminTeleportAreaRequest:
		player := s.players.byName(request.name)
		if player == nil {
			request.reply <- adminPlayerResult{err: ErrPlayerNotOnline}
			return
		}
		area, ok := s.players.areas.FindArea(request.area)
		if !ok {
			request.reply <- adminPlayerResult{
				err: fmt.Errorf("area %q not found", request.area),
			}
			return
		}
		previousAreaID := player.AreaID
		player.AreaID = area.ID
		player.X, player.Y = area.Spawn.X, area.Spawn.Y
		player.record()
		sendEvent(player, Event{
			Kind:    EventAdmin,
			Message: fmt.Sprintf("Teleported to %s", area.Name),
		})
		s.broadcastAreas(map[string]bool{
			previousAreaID: true,
			player.AreaID:  true,
		})
		request.reply <- adminPlayerResult{player: player.Player}
	case adminTeleportPlayerRequest:
		player := s.players.byName(request.name)
		if player == nil {
			request.reply <- adminPlayerResult{err: ErrPlayerNotOnline}
			return
		}
		destination := s.players.byName(request.destination)
		if destination == nil {
			request.reply <- adminPlayerResult{
				err: fmt.Errorf(
					"destination player %q is not online",
					request.destination,
				),
			}
			return
		}
		previousAreaID := player.AreaID
		player.AreaID = destination.AreaID
		player.X, player.Y = destination.X, destination.Y
		player.record()
		sendEvent(player, Event{
			Kind:    EventAdmin,
			Message: fmt.Sprintf("Teleported to %s", destination.Name),
		})
		s.broadcastAreas(map[string]bool{
			previousAreaID: true,
			player.AreaID:  true,
		})
		request.reply <- adminPlayerResult{player: player.Player}
	case adminNotifyRequest:
		player := s.players.live[request.id]
		if player == nil {
			request.reply <- false
			return
		}
		sendEvent(player, Event{Kind: EventAdmin, Message: request.message})
		request.reply <- true
	case adminSetRoleRequest:
		player := s.players.live[request.id]
		if player == nil {
			request.reply <- adminPlayerResult{err: ErrPlayerNotOnline}
			return
		}
		player.Role = request.role
		sendEvent(player, Event{
			Kind:    EventAdmin,
			Message: fmt.Sprintf("Your role is now %s", request.role),
		})
		s.broadcastArea(player.AreaID)
		request.reply <- adminPlayerResult{player: player.Player}
	case adminKickRequest:
		player, err := s.players.kick(request.id, request.reason)
		if err == nil {
			s.broadcastArea(player.AreaID)
		}
		request.reply <- adminPlayerResult{player: player, err: err}
	}
}

func onlinePlayerResult(player *activePlayer) adminPlayerResult {
	if player == nil {
		return adminPlayerResult{err: ErrPlayerNotOnline}
	}
	return adminPlayerResult{player: player.Player}
}

func (s *runtimeState) snapshot(areaID string) Snapshot {
	return s.players.snapshot(areaID, s.enemies.live, s.loot.dropsInArea(areaID))
}

func (s *runtimeState) broadcastArea(areaID string) {
	s.players.broadcastArea(s.snapshot, areaID)
	delete(s.pendingAreas, areaID)
}

func (s *runtimeState) broadcastAreas(areaIDs map[string]bool) {
	s.players.broadcastAreas(s.snapshot, areaIDs)
	for areaID := range areaIDs {
		delete(s.pendingAreas, areaID)
	}
}
