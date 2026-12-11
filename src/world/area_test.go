package world

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sshrpg/src/config"
	"sshrpg/src/enemy"
	"sshrpg/src/item"
	"sshrpg/src/npc"
	"sshrpg/src/quest"
)

func TestLoadAreasValidatesInterAreaWaypoints(t *testing.T) {
	directory := t.TempDir()
	writeArea(t, directory, "one.json", `{
		"id":"one","name":"One","palette":"verdant","layout":["###","#.#","###"],
		"spawn":{"x":1,"y":1},
		"waypoints":[{"x":1,"y":1,"destination_area":"two","destination_x":1,"destination_y":1}]
	}`)
	writeArea(t, directory, "two.json", `{
		"id":"two","name":"Two","layout":["###","#.#","###"],
		"spawn":{"x":1,"y":1},"waypoints":[]
	}`)

	areas, err := LoadAreas(directory)
	if err != nil {
		t.Fatal(err)
	}
	one, ok := areas.Area("one")
	if !ok || one.Name != "One" || one.Palette != "verdant" ||
		one.Width != 3 || one.Height != 3 {
		t.Fatalf("unexpected area: %#v", one)
	}
	two, _ := areas.Area("two")
	waypoint, ok := one.Waypoint(Point{X: 1, Y: 1})
	if !ok || waypoint.Destination != two {
		t.Fatalf("waypoint destination was not resolved: %#v", waypoint)
	}
}

func TestLoadAreasRejectsUnknownDestination(t *testing.T) {
	directory := t.TempDir()
	writeArea(t, directory, "one.json", `{
		"id":"one","name":"One","layout":["###","#.#","###"],
		"spawn":{"x":1,"y":1},
		"waypoints":[{"x":1,"y":1,"destination_area":"missing","destination_x":1,"destination_y":1}]
	}`)
	if _, err := LoadAreas(directory); err == nil {
		t.Fatal("expected unknown waypoint destination to fail validation")
	}
}

func TestBundledConfigurationIsValid(t *testing.T) {
	items, err := item.LoadItems(filepath.Join("..", "..", "content", "items"))
	if err != nil {
		t.Fatal(err)
	}
	enemies, err := enemy.LoadEnemies(
		filepath.Join("..", "..", "content", "enemies"), items,
	)
	if err != nil {
		t.Fatal(err)
	}
	quests, err := quest.LoadQuests(
		filepath.Join("..", "..", "content", "quests"), items,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := quests.ValidateObjectives(enemies); err != nil {
		t.Fatal(err)
	}
	objects, err := LoadMapObjects(
		filepath.Join("..", "..", "content", "objects"),
	)
	if err != nil {
		t.Fatal(err)
	}
	areas, err := LoadAreas(
		filepath.Join("..", "..", "content", "areas"),
		References{
			Items: items, Enemies: enemies, Quests: quests, Objects: objects,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	game, err := config.LoadGame(filepath.Join("..", "..", "content", "game.json"))
	if err != nil {
		t.Fatal(err)
	}
	spawn := game.DefaultSpawn
	if err := areas.SetDefaultSpawn(spawn.AreaID, Point{X: spawn.X, Y: spawn.Y}); err != nil {
		t.Fatalf("bundled default spawn: %v", err)
	}
}

func TestEnemySpawnValidation(t *testing.T) {
	enemies, err := enemy.NewEnemies([]enemy.Definition{{
		ID: "slime", Name: "Slime", Visual: []string{"(s)"}, Health: 3, Experience: 1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewAreas([]AreaDefinition{{
		ID: "one", Name: "One", Layout: []string{"#####", "#...#", "#####"},
		Spawn: Point{X: 1, Y: 1},
		EnemySpawns: []EnemySpawnDefinition{{
			EnemyID: "missing", X: 1, Y: 1, Width: 3, Height: 1,
			MaxEnemies: 2, RespawnSeconds: 5,
		}},
	}}, References{Enemies: enemies}); err == nil {
		t.Fatal("expected unknown enemy reference to fail")
	}
}

func TestWorldSizeBudgets(t *testing.T) {
	full := AreaDefinition{Width: maxAreaSide, Height: maxAreaSide}
	areas := make([]AreaDefinition, maxWorldCells/(maxAreaSide*maxAreaSide))
	for i := range areas {
		areas[i] = full
	}
	areas[0].EnemySpawns = []EnemySpawnDefinition{{
		Width: maxAreaSide, Height: maxAreaSide, MaxEnemies: maxWorldEnemies,
	}}
	if err := validateWorldSize(areas); err != nil {
		t.Fatalf("rejected content at the published limits: %v", err)
	}
	if err := validateWorldSize(append(areas, AreaDefinition{Layout: []string{"."}})); err == nil || !strings.Contains(err.Error(), "map cells") {
		t.Fatalf("one extra explicit map tile: %v", err)
	}
	extra := EnemySpawnDefinition{Width: 1, Height: 1, MaxEnemies: 1}
	areas[0].EnemySpawns[0].MaxEnemies--
	areas[0].EnemySpawns = append(areas[0].EnemySpawns, extra)
	if err := validateWorldSize(areas); err == nil || !strings.Contains(err.Error(), "spawn cells") {
		t.Fatalf("one extra overlapping spawn tile: %v", err)
	}
	areas[1].EnemySpawns = []EnemySpawnDefinition{extra}
	areas[0].EnemySpawns[0].Width--
	if err := validateWorldSize(areas); err == nil || !strings.Contains(err.Error(), "population") {
		t.Fatalf("one extra enemy across areas: %v", err)
	}
}

func TestMapRejectsUnboundedDimensions(t *testing.T) {
	for _, d := range []AreaDefinition{
		{Width: math.MaxInt, Height: math.MaxInt},
		{Width: 4, Height: maxAreaSide + 1},
		{Layout: []string{strings.Repeat("≈", maxAreaSide+1)}},
	} {
		d.ID, d.Name = "test", "Test"
		if _, err := NewAreas([]AreaDefinition{d}); err == nil || !strings.Contains(err.Error(), "width and height") {
			t.Fatalf("oversized layout: %v", err)
		}
	}
	for _, region := range []EnemySpawnDefinition{
		{X: -1, Width: 2, Height: 1}, {Y: -1, Width: 1, Height: 2},
		{X: 2, Width: 2, Height: 1}, {Y: 2, Width: 1, Height: 2},
		{X: math.MaxInt, Width: 2, Height: 1}, {Y: 1, Width: 1, Height: math.MaxInt},
		{Width: 0, Height: 1},
	} {
		d := AreaDefinition{ID: "test", Name: "Test", Width: 3, Height: 3, EnemySpawns: []EnemySpawnDefinition{region}}
		if _, err := NewAreas([]AreaDefinition{d}); err == nil || !strings.Contains(err.Error(), "rectangle") {
			t.Fatalf("out-of-bounds spawn %+v: %v", region, err)
		}
	}
}

func TestSpawnUsesOnlyLegalTiles(t *testing.T) {
	items, err := item.NewItems([]item.Definition{{ID: "ore", Name: "Ore", Type: item.TypeMaterial, MaxStack: 2}})
	if err != nil {
		t.Fatal(err)
	}
	enemies, err := enemy.NewEnemies([]enemy.Definition{{ID: "bat", Name: "Bat", Visual: []string{"b"}, Health: 1, Experience: 1}})
	if err != nil {
		t.Fatal(err)
	}
	refs := References{Items: items, Enemies: enemies}
	d := AreaDefinition{
		ID: "field", Name: "Field", Layout: []string{".≈.."},
		NPCs: []npc.Config{{ID: "mira", Name: "Mira", Type: npc.TypeShop, X: 2,
			Stock: []npc.ShopItemConfig{{ItemID: "ore", BuyPrice: 1}}}},
		EnemySpawns: []EnemySpawnDefinition{{EnemyID: "bat", X: 1, Width: 3, Height: 1, MaxEnemies: 2, RespawnSeconds: 1}},
	}
	areas, err := NewAreas([]AreaDefinition{d}, refs)
	if err != nil {
		t.Fatal(err)
	}
	system := newEnemySystem(areas)
	system.populate()
	if len(system.live) != 2 {
		t.Fatalf("spawned %d enemies, want 2 sharing the only legal tile", len(system.live))
	}
	for _, e := range system.live {
		if e.X != 3 || e.Y != 0 {
			t.Fatalf("enemy on illegal tile (%d,%d)", e.X, e.Y)
		}
	}
	d.EnemySpawns[0].Width--
	if _, err := NewAreas([]AreaDefinition{d}, refs); err == nil || !strings.Contains(err.Error(), "walkable tile") {
		t.Fatalf("region covering only blocked terrain and an NPC: %v", err)
	}
}

func TestGeneratedAreaUsesBlankWalkableFloorAndFeatures(t *testing.T) {
	areas, err := NewAreas([]AreaDefinition{{
		ID: "generated", Name: "Generated", Width: 7, Height: 5,
		Spawn: Point{X: 1, Y: 1},
		Features: []TileRect{{
			X: 3, Y: 2, Width: 1, Height: 1, Tile: "#",
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	area, _ := areas.Area("generated")
	if floor := area.Tile(Point{X: 2, Y: 2}); floor != '.' {
		t.Fatalf("generated floor = %q, want invisible floor tile", floor)
	}
	if !area.Walkable(Point{X: 2, Y: 2}) {
		t.Fatal("generated floor is not walkable")
	}
	if wall := area.Tile(Point{X: 3, Y: 2}); wall != '#' {
		t.Fatalf("generated feature = %q, want wall", wall)
	}
}

func TestGeneratedAreaCarvesOpeningsForEdgeWaypoints(t *testing.T) {
	areas, err := NewAreas([]AreaDefinition{
		{
			ID: "one", Name: "One", Width: 7, Height: 7,
			Spawn: Point{X: 4, Y: 5},
			Waypoints: []WaypointDefinition{{
				X: 1, Y: 2, Width: 3, Height: 3,
				DestinationArea: "two", DestinationX: 1, DestinationY: 1,
			}},
		},
		{
			ID: "two", Name: "Two",
			Layout: []string{"###", "#.#", "###"},
			Spawn:  Point{X: 1, Y: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	area, _ := areas.Area("one")
	for y := 2; y <= 4; y++ {
		point := Point{X: 0, Y: y}
		if !area.Walkable(point) {
			t.Fatalf("edge waypoint tile at (%d,%d) was not opened", point.X, point.Y)
		}
		if _, ok := area.Waypoint(point); !ok {
			t.Fatalf("edge opening at (%d,%d) is not a waypoint", point.X, point.Y)
		}
	}
	if area.Walkable(Point{X: 0, Y: 1}) {
		t.Fatal("edge outside the waypoint opening became walkable")
	}
}

func TestGeneratedAreaKeepsInteriorWaypointsInsideBorder(t *testing.T) {
	areas, err := NewAreas([]AreaDefinition{
		{
			ID: "one", Name: "One", Width: 7, Height: 7,
			Spawn: Point{X: 1, Y: 1},
			Waypoints: []WaypointDefinition{{
				X: 3, Y: 3, DestinationArea: "two",
				DestinationX: 1, DestinationY: 1,
			}},
		},
		{
			ID: "two", Name: "Two",
			Layout: []string{"###", "#.#", "###"},
			Spawn:  Point{X: 1, Y: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	area, _ := areas.Area("one")
	if _, ok := area.Waypoint(Point{X: 3, Y: 3}); !ok {
		t.Fatal("interior waypoint was not retained")
	}
	if area.Walkable(Point{X: 3, Y: 0}) {
		t.Fatal("interior waypoint opened the generated border")
	}
}

func TestSemanticTerrainTilesControlMovement(t *testing.T) {
	area := &Area{
		Layout: []string{"#T~≈*fW=.^"},
		Width:  10, Height: 1,
	}
	for x, tile := range []rune("#T~≈*fW") {
		if area.Walkable(Point{X: x, Y: 0}) {
			t.Fatalf("tile %q should block movement", tile)
		}
	}
	for x, tile := range []rune("=.^") {
		point := Point{X: x + 7, Y: 0}
		if !area.Walkable(point) {
			t.Fatalf("tile %q should allow movement", tile)
		}
	}
}

func TestDefaultSpawnMustBeWalkableInKnownArea(t *testing.T) {
	areas, err := NewAreas([]AreaDefinition{{
		ID: "one", Name: "One", Layout: []string{"###", "#.#", "###"},
		Spawn: Point{X: 1, Y: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := areas.SetDefaultSpawn("missing", Point{X: 1, Y: 1}); err == nil {
		t.Fatal("expected unknown default spawn area to fail")
	}
	if err := areas.SetDefaultSpawn("one", Point{X: 0, Y: 0}); err == nil {
		t.Fatal("expected blocked default spawn point to fail")
	}
	if err := areas.SetDefaultSpawn("one", Point{X: 1, Y: 1}); err != nil {
		t.Fatal(err)
	}
	area, point := areas.DefaultSpawn()
	canonical, _ := areas.Area("one")
	if area.ID != "one" || point != (Point{X: 1, Y: 1}) {
		t.Fatalf("unexpected default spawn: %s %#v", area.ID, point)
	}
	if area != canonical {
		t.Fatal("default spawn did not retain the canonical area reference")
	}
}

func TestShopNPCConfigurationAndItemValidation(t *testing.T) {
	items, err := item.NewItems([]item.Definition{{
		ID: "potion", Name: "Potion", Description: "Restores health.",
		Type: item.TypeConsumable,
		Effects: []item.Effect{{
			Type: item.EffectRestoreHealth, Amount: 5,
		}},
		MaxStack: 10,
	}})
	if err != nil {
		t.Fatal(err)
	}
	areas, err := NewAreas([]AreaDefinition{{
		ID: "market", Name: "Market",
		Layout: []string{"#####", "#...#", "#####"},
		Spawn:  Point{X: 1, Y: 1},
		NPCs: []npc.Config{{
			ID: "merchant", Name: "Mira", Type: npc.TypeShop, X: 2, Y: 1,
			Stock: []npc.ShopItemConfig{{
				ItemID: "potion", BuyPrice: 10,
			}},
		}},
	}}, References{Items: items})
	if err != nil {
		t.Fatal(err)
	}
	area, _ := areas.Area("market")
	npc, ok := area.NPCAt(Point{X: 2, Y: 1})
	if !ok || npc.Name != "Mira" || npc.Stock[0].Item == nil ||
		npc.Stock[0].Item.Name != "Potion" {
		t.Fatalf("unexpected NPC: %#v", npc)
	}
	indexed, indexedArea, ok := areas.NPC("merchant")
	if !ok || indexed != npc || indexedArea != area {
		t.Fatal("NPC index did not retain canonical references")
	}
}

func TestShopNPCRejectsInvalidStockPrices(t *testing.T) {
	_, err := NewAreas([]AreaDefinition{{
		ID: "market", Name: "Market",
		Layout: []string{"#####", "#...#", "#####"},
		Spawn:  Point{X: 1, Y: 1},
		NPCs: []npc.Config{{
			ID: "merchant", Name: "Mira", Type: npc.TypeShop, X: 2, Y: 1,
			Stock: []npc.ShopItemConfig{{
				ItemID: "potion", BuyPrice: 0,
			}},
		}},
	}})
	if err == nil {
		t.Fatal("expected non-positive shop buy price to fail")
	}
}

func TestAreasRequireGloballyUniqueNPCIDs(t *testing.T) {
	items, err := item.NewItems([]item.Definition{{
		ID: "potion", Name: "Potion",
		Type: item.TypeConsumable,
		Effects: []item.Effect{{
			Type: item.EffectRestoreHealth, Amount: 5,
		}},
		MaxStack: 10,
	}})
	if err != nil {
		t.Fatal(err)
	}
	definitions := make([]AreaDefinition, 2)
	for index, areaID := range []string{"one", "two"} {
		definitions[index] = AreaDefinition{
			ID: areaID, Name: areaID,
			Layout: []string{"#####", "#...#", "#####"},
			Spawn:  Point{X: 1, Y: 1},
			NPCs: []npc.Config{{
				ID: "shared_merchant", Name: "Merchant",
				Type: npc.TypeShop, X: 2, Y: 1,
				Stock: []npc.ShopItemConfig{{
					ItemID: "potion", BuyPrice: 10,
				}},
			}},
		}
	}
	if _, err := NewAreas(definitions, References{Items: items}); err == nil {
		t.Fatal("expected duplicate NPC IDs across areas to fail")
	}
}

func writeArea(t *testing.T, directory, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}
