package world

import (
	"testing"
	"time"

	"sshrpg/src/item"
)

func TestGroundPickupRangeAndDeadline(t *testing.T) {
	now := time.Unix(100, 0)
	deadline := now.Add(5 * time.Minute)
	loot := newLootSystem()
	player := &activePlayer{Player: Player{AreaID: "mine"}}
	far := &GroundItem{ID: 1, AreaID: "mine", X: pickupRange + 1}
	other := &GroundItem{ID: 2, AreaID: "town"}
	near := &GroundItem{ID: 3, AreaID: "mine", X: pickupRange}
	for _, drop := range []*GroundItem{far, other, near} {
		loot.place(drop, now)
	}
	if got := loot.take(player, deadline.Add(-time.Nanosecond)); got != near {
		t.Fatalf("last instant pickup = %v, want nearby mine drop", got)
	}
	if got := loot.take(player, deadline.Add(-time.Nanosecond)); got != nil {
		t.Fatalf("claimed or unreachable drop picked up: %v", got)
	}
	player.X = far.X
	if got := loot.take(player, deadline); got != nil {
		t.Fatalf("expired drop picked up at deadline: %v", got)
	}
}

func TestFailedPickupUnderGroundPressure(t *testing.T) {
	s := &runtimeState{loot: newLootSystem(), pendingAreas: make(map[string]bool)}
	now := time.Now()
	original := &GroundItem{ID: 1, AreaID: "mine", X: 8, Y: 9, Item: &item.Definition{Type: item.TypeEquipment}}
	player := &activePlayer{Player: Player{AreaID: original.AreaID, X: original.X, Y: original.Y}}
	s.loot.place(original, now.Add(-10*time.Minute))
	claim := s.loot.take(player, now.Add(-9*time.Minute))
	if claim != original {
		t.Fatal("failed to claim original drop")
	}
	s.claims++
	s.tick(now)
	other := &GroundItem{ID: 2, AreaID: "town", Item: &item.Definition{Type: item.TypeConsumable}}
	s.loot.place(other, now)
	material := &item.Definition{Type: item.TypeMaterial}
	for id := uint64(3); id <= 131; id++ {
		s.loot.place(&GroundItem{ID: id, AreaID: "mine", Item: material}, now)
	}
	check := func(first uint64, last *GroundItem) {
		t.Helper()
		drops := s.loot.dropsInArea("mine")
		if len(drops) != 128 {
			t.Fatalf("mine has %d live drops, want 128", len(drops))
		}
		for i, drop := range drops {
			if i == 127 && last != nil {
				if drop != last {
					t.Fatalf("newest drop = %v, want original claim %v", drop, last)
				}
			} else if drop.ID != first+uint64(i) {
				t.Fatalf("drop %d = %d, want %d", i, drop.ID, first+uint64(i))
			}
		}
	}
	check(4, nil)
	s.finishPickup(pickupCompletion{restore: claim, done: make(chan struct{})})
	check(5, original)
	if drops := s.loot.dropsInArea("town"); len(drops) != 1 || drops[0] != other {
		t.Fatal("mine eviction changed another area's drops")
	}
	if got := s.loot.take(player, now.Add(5*time.Minute-time.Nanosecond)); got != original || got.X != 8 || got.Y != 9 || got.ID != 1 || got.Item.Type != item.TypeEquipment {
		t.Fatalf("restored pickup lacks fresh lifetime or original contents: %v", got)
	}
}

func TestGroundExpiryBroadcast(t *testing.T) {
	now := time.Unix(100, 0)
	areas := &Areas{areas: map[string]*Area{"mine": {ID: "mine"}, "town": {ID: "town"}}}
	s := newRuntimeState(&Manager{areas: areas})
	watch := func(id int64, areaID string) *activePlayer {
		p := &activePlayer{Player: Player{ID: id, AreaID: areaID}, updates: make(chan Snapshot, 1)}
		s.players.live[id] = p
		return p
	}
	mine, town := watch(1, "mine"), watch(2, "town")
	for _, areaID := range []string{"mine", "empty"} {
		s.loot.place(&GroundItem{AreaID: areaID, ID: 1}, now)
	}
	s.loot.place(&GroundItem{AreaID: "mine", ID: 2}, now.Add(time.Second))
	s.loot.place(&GroundItem{AreaID: "town", ID: 3}, now.Add(time.Second))
	s.broadcastArea("mine")
	before := <-mine.updates
	s.tick(now.Add(5*time.Minute - time.Nanosecond))
	if len(s.pendingAreas) != 0 {
		t.Fatal("tick scheduled an update before expiry")
	}
	s.tick(now.Add(5 * time.Minute))
	if len(s.loot.dropsInArea("empty")) != 0 {
		t.Fatal("unoccupied area retained expired loot")
	}
	s.broadcastAreas(s.pendingAreas)
	select {
	case snapshot := <-mine.updates:
		if len(snapshot.Drops) != 1 || snapshot.Drops[0].ID != 2 {
			t.Fatalf("post-expiry drops = %v, want only surviving drop 2", snapshot.Drops)
		}
	default:
		t.Fatal("expiry did not reach the affected player")
	}
	select {
	case <-town.updates:
		t.Fatal("expiry broadcast reached an unaffected area")
	default:
	}
	if len(before.Drops) != 2 || before.Drops[0].ID != 1 || before.Drops[1].ID != 2 {
		t.Fatalf("expiry rewrote a previously delivered snapshot: %v", before.Drops)
	}
}
