# Content author guide

Use this guide to build a world from JSON without changing the engine.
Run the commands from the repository root. For an example of how areas and
quests fit together, see the [bundled world](world.md).

Each JSON file in a content directory defines exactly one object. Filenames are
for organization; references use the object's `id`.

Definitions load in dependency order:

```text
items → enemies → quests → areas
```

This lets the loader resolve IDs once and retain canonical references:

- Enemy drops resolve item definitions.
- Quest objectives resolve item definitions.
- Area enemy spawns resolve enemy definitions.
- Shop stock resolves item definitions.
- Quest-giver NPCs resolve quest definitions.
- Waypoints resolve destination areas.

The server rejects unknown JSON fields, malformed definitions, duplicate IDs,
invalid coordinates, blocked destinations, and unresolved references at
startup. Non-JSON files in the content directories are ignored.

## Create a custom game

The easiest starting point is to copy the bundled directory:

```sh
cp -R content my-game
```

Then:

1. Change `my-game/game.json` to select the global starting location.
2. Add or remove one-definition JSON files in the typed directories.
3. Keep referenced IDs consistent.
4. Start the engine with the [custom content paths](operators.md#configuration).
5. Run `make test` after engine changes; start the server to validate custom
   content as a complete dependency graph.

## Global game configuration

`GAME_CONFIG_PATH` selects where new and defeated players spawn. It is also the
fallback when a saved character references an area that no longer exists.

```json
{
  "default_spawn": {
    "area_id": "starter_area",
    "x": 1,
    "y": 1
  }
}
```

The area must exist and the coordinate must be walkable.

## Items

Add one file per item to `ITEMS_PATH`:

```json
{
  "id": "minor_tonic",
  "name": "Minor Tonic",
  "description": "Restores a little health.",
  "type": "consumable",
  "sell_price": 4,
  "effects": [
    { "type": "restore_health", "amount": 5 }
  ],
  "max_stack": 10
}
```

Supported item types are:

- `material`: stackable inventory content without effects or equipment stats.
- `consumable`: requires at least one supported effect. Currently,
  `restore_health` is available.
- `equipment`: requires `max_stack: 1` and an `equipment_slot`.

Equipment slots are `helmet`, `weapon`, `armor`, `boots`, `gloves`, and `legs`.
Set a positive `sell_price` to let every shop buy the item. Omitting it or
setting it to `0` makes the item unsellable.
Equipment may provide non-negative `attack`, `defense`, and `vitality` stats:

```json
{
  "id": "training_blade",
  "name": "Training Blade",
  "description": "A simple practice weapon.",
  "type": "equipment",
  "sell_price": 15,
  "equipment_slot": "weapon",
  "stats": {
    "attack": 1
  },
  "max_stack": 1
}
```

IDs must be unique and contain only lowercase letters, numbers, underscores, or
hyphens.

## Enemies

Add one file per enemy to `ENEMIES_PATH`:

```json
{
  "id": "moss_beast",
  "name": "Moss Beast",
  "description": "A slow creature covered in forest growth.",
  "health": 8,
  "damage": 2,
  "experience": 60,
  "drops": [
    { "item_id": "minor_tonic", "chance": 0.1 }
  ],
  "visual": [
    " .-. ",
    "(o_o)"
  ]
}
```

`visual` accepts one to five rows of printable ASCII, with at most 15 characters
per row. Drop chances must be greater than `0` and at most `1`. Set `damage` to
`0` for a peaceful enemy that wanders without pursuing or attacking players.

Enemy definitions describe a type. Areas decide where instances spawn.

## Quests

Add one file per quest to `QUESTS_PATH`:

```json
{
  "id": "supply_tonics",
  "name": "Supply Tonics",
  "description": "Retrieve spare tonics from creatures outside town.",
  "objective": {
    "item_id": "minor_tonic",
    "quantity": 4
  },
  "reward": {
    "gold": 25
  },
  "dialogue": {
    "offer": "Could you recover four spare tonics?",
    "in_progress": "I still need those four tonics.",
    "ready": "Excellent. Let me take those tonics.",
    "completed": "Those supplies will help a great deal."
  }
}
```

The current quest objective retrieves a quantity of one item. The objective item
must be dropped by at least one loaded enemy. Quest completion and progress are
persistent, and a character cannot complete the same quest twice.

## Areas

Add one file per area to `AREAS_PATH`. An area can use either an explicit
`layout` or a generated rectangular layout.

An explicit layout gives direct control over every tile:

```json
{
  "id": "starter_area",
  "name": "Starter Area",
  "palette": "verdant",
  "layout": [
    "############",
    "#..........#",
    "#..........#",
    "############"
  ],
  "spawn": { "x": 1, "y": 1 },
  "waypoints": []
}
```

A generated layout is more compact for large areas:

```json
{
  "id": "starter_area",
  "name": "Starter Area",
  "palette": "verdant",
  "width": 96,
  "height": 40,
  "border_tile": "#",
  "features": [
    { "x": 20, "y": 8, "width": 3, "height": 12, "tile": "#" }
  ],
  "spawn": { "x": 8, "y": 19 },
  "enemy_spawns": [],
  "npcs": [],
  "waypoints": []
}
```

Generated layouts use an invisible, walkable floor. `features` are rectangles
applied over that floor. Terrain tiles have consistent visual and movement
semantics:

| Tile | Terrain | Movement |
|---|---|---|
| `#` | Regional wall or rock | Blocked |
| `T` | Tree or dense vegetation | Blocked |
| `~` | Water | Blocked |
| `≈` | Lava | Blocked |
| `*` | Ice or crystal | Blocked |
| `f` | Campfire, rendered as an orange flame | Blocked |
| `W` | Stone town well | Blocked |
| `=` | Bridge, gate, or door | Walkable |
| `^` | Landmark | Walkable |
| `.` | Invisible ground | Walkable |

Other printable feature tiles are walkable and use the regional accent.
Layout rows must have equal width. `palette` controls the regional wall and
accent colors and can be `stone`, `verdant`, `redwood`, `marsh`, `coastal`,
`frost`, `ember`, `sunlit`, `crystal`, `astral`, `village`, or `iron`. An
omitted or unknown palette uses `stone`.

Each area can be up to 1,024 tiles wide and 1,024 tiles high. Across the
world, explicit and generated layouts together may cover 4,194,304 tiles.
Enemy spawn rectangles must fit entirely inside their area and include a
walkable tile not occupied by an NPC. Their combined area cannot exceed
1,048,576 tiles (overlaps count for each region), and their `max_enemies`
values must be positive and sum to at most 4,096 across the world.

In generated layouts, a waypoint placed one tile inside a map boundary is
automatically extended through that boundary and carves a walkable opening in
the border. Interior waypoints remain regular portal regions. Explicit layouts
retain full control and must include their own walkable edge opening.

### Reusable map objects

Static multi-tile assets can be defined once in `OBJECTS_PATH` and stamped
into any generated or explicit area layout. Spaces in an object layout are
transparent:

```json
{
  "id": "campfire",
  "layout": [
    " = ",
    "=f=",
    " = "
  ]
}
```

Areas place an object using the top-left coordinate of its layout:

```json
{
  "objects": [
    { "object_id": "campfire", "x": 77, "y": 33 }
  ]
}
```

Objects are applied after area `features`, in placement order. Every object
must fit entirely within the area. Unknown IDs, malformed layouts, and
out-of-bounds placements prevent the server from starting. Stamping happens
once while loading content, so map objects add no rendering or tick overhead.
The bundled definitions include campfires, braziers, a multi-tile town well,
horizontal and vertical bridges, irregular lakes, and two forest-grove sizes.

The area-level `spawn` is a local fallback when a character has valid `area_id`
but invalid saved coordinates. It is distinct from `game.json`'s global spawn.

### Enemy spawn regions

An enemy spawn owns a rectangular roaming region:

```json
{
  "enemy_id": "moss_beast",
  "x": 20,
  "y": 8,
  "width": 30,
  "height": 18,
  "max_enemies": 4,
  "respawn_seconds": 12
}
```

`max_enemies` limits living instances belonging to that spawn. Defeated enemies
are replaced at the configured interval until the cap is restored.

### Waypoints

A waypoint is a walkable trigger rectangle with an explicit destination:

```json
{
  "x": 92,
  "y": 18,
  "width": 3,
  "height": 3,
  "destination_area": "next_area",
  "destination_x": 4,
  "destination_y": 19
}
```

Walking onto any trigger tile moves the player directly to the destination.
Waypoint arrival does not use the destination area's `spawn`. Define a return
waypoint when travel should be bidirectional.

### NPCs

NPCs are positioned inside an area. IDs must be globally unique.

A shop references the items it sells and defines their purchase prices.
Resale prices come from the item definitions, so shops can buy items they do
not stock:

```json
{
  "id": "town_shop",
  "name": "Merchant",
  "type": "shop",
  "x": 12,
  "y": 18,
  "stock": [
    { "item_id": "minor_tonic", "buy_price": 10 }
  ]
}
```

A quest giver references loaded quests:

```json
{
  "id": "town_researcher",
  "name": "Researcher",
  "type": "quest_giver",
  "x": 18,
  "y": 18,
  "quests": ["supply_tonics"]
}
```

NPC coordinates must be walkable and cannot overlap the relevant spawn
positions.
