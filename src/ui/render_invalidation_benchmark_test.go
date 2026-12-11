package ui

import (
	"fmt"
	"slices"
	"testing"

	"sshrpg/src/domain"
	"sshrpg/src/enemy"
	"sshrpg/src/item"
	"sshrpg/src/world"
)

// One UI recipient comparing two distinct broadcasts; delivery and rendering
// are not timed. All entities are visible so no offscreen shortcut applies.
func BenchmarkSnapshotAffectsView(b *testing.B) {
	for _, size := range []struct{ players, enemies, drops int }{
		{1, 2, 4}, {16, 16, 32}, {64, 16, 128},
	} {
		name := fmt.Sprintf("unchanged/players=%d/enemies=%d/drops=%d", size.players, size.enemies, size.drops)
		b.Run(name, func(b *testing.B) {
			area := &world.Area{ID: "field", Width: 160, Height: 48}
			previous := world.Snapshot{Area: area}
			position := func(i int) (int, int) { return 64 + i%32, 20 + i%9 }
			for i := range size.players {
				x, y := position(i)
				previous.Players = append(previous.Players, world.Player{ID: int64(i + 1), Name: fmt.Sprintf("P%d", i), AreaID: area.ID, X: x, Y: y, Health: 10})
			}
			bat := &enemy.Definition{Name: "Bat", Health: 3}
			for i := range size.enemies {
				x, y := position(i + size.players)
				previous.Enemies = append(previous.Enemies, world.Enemy{ID: uint64(i + 1), Definition: bat, AreaID: area.ID, X: x, Y: y, Health: bat.Health})
			}
			ore := &item.Definition{ID: "ore", Name: "Ore"}
			for i := range size.drops {
				x, y := position(i + size.players + size.enemies)
				previous.Drops = append(previous.Drops, world.GroundItem{ID: uint64(i + 1), Item: ore, AreaID: area.ID, X: x, Y: y})
			}
			// Players and enemies come from maps, while drops keep placement order.
			next := world.Snapshot{Area: area, Players: slices.Clone(previous.Players), Enemies: slices.Clone(previous.Enemies), Drops: slices.Clone(previous.Drops)}
			slices.Reverse(next.Players)
			slices.Reverse(next.Enemies)
			self := &domain.Character{ID: previous.Players[size.players/2].ID}
			b.ReportAllocs()
			for b.Loop() {
				if snapshotAffectsView(previous, next, self, 80, 24) {
					b.Fatal("unchanged snapshot invalidated the view")
				}
			}
		})
	}
}
