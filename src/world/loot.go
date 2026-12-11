package world

import (
	mathrand "math/rand/v2"
	"slices"
	"time"
)

const (
	maxAreaDrops = 128
	groundTTL    = 5 * time.Minute
)

type lootSystem struct {
	byArea map[string][]*GroundItem // Oldest ground placement first, including restored claims.
	nextID uint64
}

func (item *GroundItem) isWithinPickupRange(player *activePlayer) bool {
	return player.isWithin(item.AreaID, item.X, item.Y, pickupRange)
}

func newLootSystem() lootSystem {
	return lootSystem{byArea: make(map[string][]*GroundItem)}
}

func (s *lootSystem) dropsInArea(areaID string) []*GroundItem {
	return s.byArea[areaID]
}

func (s *lootSystem) expireArea(areaID string, now time.Time) bool {
	drops := s.byArea[areaID]
	n := 0
	for n < len(drops) && !now.Before(drops[n].expiresAt) {
		n++
	}
	if n == 0 {
		return false
	}
	if n == len(drops) {
		delete(s.byArea, areaID)
	} else {
		s.byArea[areaID] = slices.Delete(drops, 0, n)
	}
	return true
}

func (s *lootSystem) place(drop *GroundItem, now time.Time) {
	s.expireArea(drop.AreaID, now)
	drops := s.byArea[drop.AreaID]
	if len(drops) == maxAreaDrops {
		drops = slices.Delete(drops, 0, 1)
	}
	drop.expiresAt = now.Add(groundTTL)
	s.byArea[drop.AreaID] = append(drops, drop)
}

func (s *lootSystem) rollDrops(target *Enemy) {
	now := time.Now()
	for _, drop := range target.Definition.Drops {
		if mathrand.Float64() > drop.Chance {
			continue
		}
		if drop.Item == nil {
			continue
		}
		s.nextID++
		s.place(&GroundItem{
			ID: s.nextID, Item: drop.Item,
			AreaID: target.AreaID, X: target.X, Y: target.Y,
		}, now)
	}
}

func (s *lootSystem) take(player *activePlayer, now time.Time) *GroundItem {
	if player == nil {
		return nil
	}
	drops := s.byArea[player.AreaID]
	for i, drop := range drops {
		if now.Before(drop.expiresAt) && drop.isWithinPickupRange(player) {
			if len(drops) == 1 {
				delete(s.byArea, player.AreaID)
			} else {
				s.byArea[player.AreaID] = slices.Delete(drops, i, i+1)
			}
			return drop
		}
	}
	return nil
}
