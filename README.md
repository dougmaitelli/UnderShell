<p align="center">
  <img src="docs/assets/logo.png" alt="UnderShell — a mossy stone shell prompt beside a hooded explorer holding a lantern" width="320">
</p>

# UnderShell

UnderShell is a configurable multiplayer RPG engine that runs over SSH and
renders its interface in the terminal. Players need only a standard SSH client;
their public-key fingerprint is their persistent identity.

[Build the gameplay demo locally](demo/README.md) to see a shop purchase, a quest,
and a slime encounter captured over SSH.

The engine provides:

- A shared, continuously ticking world with connected areas
- Server-authoritative movement, combat, enemies, drops, and respawning
- Persistent characters, inventories, equipment, progression, gold, and quests
- Shops, quest-giver NPCs, dialogue, chat, and event overlays
- JSON-defined areas, items, enemies, quests, spawns, NPCs, and waypoints
- Strict startup validation and resolved references between definitions

The bundled content is an example game built with the engine. Its topology and
progression are documented separately in [docs/world.md](docs/world.md).

## Play the public release

No game client or local server is required. If you already have an SSH key
you want to play with and it's your client's default, connect directly:

```sh
ssh undershell.dev
```

If you don't have a key or want one just for UnderShell, create it once
before connecting. Don't overwrite an existing key:

```sh
mkdir -p -m 700 ~/.ssh
ssh-keygen -t ed25519 -f ~/.ssh/undershell
```

Connect with that key each time you play. To select a different existing key,
substitute its path for `~/.ssh/undershell`:

```sh
ssh -i ~/.ssh/undershell -o IdentitiesOnly=yes undershell.dev
```

On your first connection, enter a character name. Keep the private key:
UnderShell recognizes your character by its SSH key on future connections.

![Two players encounter slimes beside the river in Green Meadow, as seen in an SSH terminal.](docs/assets/green-meadow.png)

Use WASD or the arrow keys to move, and press F1 in the game to see the complete
controls. A terminal at least 46 columns wide and 14 rows tall is recommended.
Larger terminals can still connect: the game renders at most 320 columns,
120 rows, and 24,000 cells, reducing the row count when needed.

## Requirements

- Go 1.26 or newer
- An OpenSSH-compatible client
- Docker, optionally, for container deployment

## Run locally

Start the server:

```sh
make run
```

The default listener is port `2222`. Create a player key and connect from
another terminal:

```sh
ssh-keygen -t ed25519 -f /tmp/sshrpg-player -N ''
ssh -p 2222 -i /tmp/sshrpg-player -o IdentitiesOnly=yes localhost
```

Each SSH key represents one character. Use another key to simulate a second
player.

To build a standalone binary:

```sh
make build
./bin/sshrpg
```

## Guides

- [Operator guide](docs/operators.md): deploy with Docker, configure SSH and storage, back up player data, and use staff commands.
- [Content author guide](docs/content-authoring.md): build a custom game with JSON areas, items, enemies, quests, and NPCs.

## Project structure

```text
.
├── content/             Bundled example game
│   ├── game.json
│   ├── areas/
│   ├── objects/
│   ├── items/
│   ├── enemies/
│   └── quests/
├── data/                Runtime database and SSH host key
├── docs/                Operator, content author, and bundled world guides
└── src/
    ├── admin/           Staff command parsing, permissions, and server console
    ├── config/          Environment and global configuration
    ├── content/         Shared strict JSON directory loader
    ├── domain/          Persistent domain types
    ├── item/            Item definitions and validation
    ├── enemy/           Enemy definitions and validation
    ├── quest/           Quest definitions and validation
    ├── npc/             NPC resolution and behavior definitions
    ├── world/           Shared runtime state and simulation
    ├── persistence/     SQLite/PostgreSQL Bun setup and migrations
    ├── repository/      Persistent data access
    ├── ui/              Per-player terminal session and rendering
    └── sshserver/       SSH authentication and session hosting
```

The world owns shared state that is ticked or broadcast to players. A UI session
owns one player's input, menus, chat focus, and rendering. Repositories isolate
persistent storage from both.

## Development

Run the complete test suite:

```sh
make test
```

Run static checks:

```sh
go vet ./...
```

The repository tests engine behavior and validation rather than asserting that
specific bundled areas, enemies, items, or quests exist.

To run the PostgreSQL integration tests, use a test cluster and a role with
`CREATEDB` (superuser is not required):

```sh
POSTGRES_TEST_DATABASE_URL='postgres://tester@localhost/postgres' make test-postgres
```

The URL names a **maintenance database**, not a database to reset. Each test
creates a randomly named database from `template0`, runs its migrations and
queries there, and drops only that database on cleanup. Do not grant `CREATEDB`
to your game server role for this purpose.

To measure one area broadcast to 1, 16, or 64 players with 16 enemies and
128 ground drops (excluding SSH and rendering), run:

```sh
GOMAXPROCS=1 go test -run '^$' -bench '^BenchmarkBroadcastArea$' -benchmem ./src/world
```

To measure one UI recipient deciding whether an unchanged 80×24 view needs
a redraw, run the snapshot comparison benchmark. All entities are visible;
the largest case matches the 64-player broadcast above. Timing excludes
snapshot construction, delivery, and drawing the frame.

```sh
GOMAXPROCS=1 go test -run '^$' -bench '^BenchmarkSnapshotAffectsView$' -benchmem ./src/ui
```

## License

The UnderShell engine (`src/`) and its build scripts are licensed under the
[GNU Affero General Public License, version 3 only](LICENSE) (`AGPL-3.0-only`).
If you modify the engine and let people play over SSH, you must prominently
offer those players the corresponding source of your modified version at no charge.

Worlds, maps, quests, dialogue, and artwork you create independently can stay
private or use a license of your choice. Loading them into UnderShell does not
put them under the engine license. The bundled example world (`content/`) and
project artwork (`docs/assets/`) are not licensed for reuse by this engine license.
