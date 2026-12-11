package world

import (
	"fmt"
	"testing"

	"sshrpg/src/enemy"
	"sshrpg/src/item"
)

func BenchmarkBroadcastArea(b *testing.B) {
	const areaID = "meadow"
	const enemyCount, dropCount = 16, 128
	gel := &item.Definition{ID: "gel", Name: "Gel", Type: item.TypeMaterial, MaxStack: 10}
	enemies, err := enemy.NewEnemies([]enemy.Definition{{
		ID: "slime", Name: "Slime", Visual: []string{"(s)"}, Health: 3, Experience: 1,
		Drops: []enemy.Drop{{Item: gel, Chance: 1}},
	}})
	if err != nil {
		b.Fatal(err)
	}
	areas, err := NewAreas([]AreaDefinition{{
		ID: areaID, Name: "Meadow", Layout: []string{"######", "#....#", "######"},
		Spawn: Point{X: 1, Y: 1},
		EnemySpawns: []EnemySpawnDefinition{{
			EnemyID: "slime", X: 2, Y: 1, Width: 1, Height: 1,
			MaxEnemies: enemyCount, RespawnSeconds: 10,
		}},
	}}, References{Enemies: enemies})
	if err != nil {
		b.Fatal(err)
	}
	for _, players := range []int{1, 16, 64} {
		b.Run(fmt.Sprintf("players=%d", players), func(b *testing.B) {
			state := newRuntimeState(&Manager{areas: areas}) // No world tickers or storage.
			for range dropCount {
				state.loot.rollDrops(state.enemies.enemy(1))
			}
			for i := range players {
				id := int64(i + 1)
				state.players.live[id] = &activePlayer{
					Player:  Player{ID: id, Name: fmt.Sprintf("Player%d", id), AreaID: areaID, X: 1, Y: 1},
					updates: make(chan Snapshot, 1),
				}
			}
			// Prime every mailbox so even the first timed send replaces a pending snapshot.
			state.broadcastArea(areaID)
			b.ReportAllocs()
			for b.Loop() {
				state.broadcastArea(areaID)
			}
			for id, player := range state.players.live {
				select {
				case snapshot := <-player.updates:
					if snapshot.Area == nil || snapshot.Area.ID != areaID || len(snapshot.Players) != players ||
						len(snapshot.Enemies) != enemyCount || len(snapshot.Drops) != dropCount {
						b.Fatalf("player %d: unexpected snapshot (players=%d enemies=%d drops=%d)",
							id, len(snapshot.Players), len(snapshot.Enemies), len(snapshot.Drops))
					}
				default:
					b.Fatalf("player %d received no snapshot", id)
				}
			}
		})
	}
}
