# Operator guide

Run the commands below from the repository root. For a first local session,
see [Run locally](../README.md#run-locally).

## Run with Docker

The Compose configuration publishes host port `22` to the game server:

```sh
cp .env.example .env
# Edit .env before starting the server.
docker compose up --build -d
ssh -i ~/.ssh/id_ed25519 game.example.com
```

Port `22` must be available. Keep administrative SSH on another port or address,
or change the published port in `compose.yaml`.

Compose runs PostgreSQL alongside the game. The `database-data` volume persists
player data and the `game-data` volume persists the SSH host key. Rebuilding the
images updates the engine and bundled content without replacing either volume.
Neither named volume is a backup; regularly back up PostgreSQL and the SSH host
key separately.

On `docker compose stop`, the game stops accepting SSH connections, disconnects
online players, and allows up to five seconds for session cleanup. It then
settles accepted pickups and flushes pending character saves before closing
the database. Compose gives the game 45 seconds before sending `SIGKILL`;
keep that grace period when deploying elsewhere. A failed final save is
reported as a shutdown error.

Set two different passwords in `.env` before first startup. `POSTGRES_USER`
and `POSTGRES_PASSWORD` are cluster administrator credentials; only the
database container receives them. The game connects as `undershell_game`
using `GAME_DB_PASSWORD`. Use URL-safe characters for that password (for
example, `openssl rand -hex 32`). The game role owns its schema and can run
its migrations, but cannot create databases or roles. Reserve the role and
schema name `undershell_game` for this purpose.

### Upgrade an existing Compose database

PostgreSQL runs initialization scripts only on an empty volume. For a volume
from the single-password deployment, keep its original `POSTGRES_DB`,
`POSTGRES_USER`, and `POSTGRES_PASSWORD`. Add a new `GAME_DB_PASSWORD` to
`.env`, then run:

```sh
set -e
docker compose stop game
umask 077
docker compose exec -T database sh -c 'exec pg_dump -Fc -U "$POSTGRES_USER" -d "$POSTGRES_DB"' > "$HOME/undershell-$(date +%Y%m%d-%H%M%S).dump"
docker compose up -d --wait database
docker compose exec -T database sh -c 'exec psql -X -U "$POSTGRES_USER" -d "$POSTGRES_DB" -f /docker-entrypoint-initdb.d/10-game-role.sql'
docker compose up -d --build game
```

Keep the backup outside the repository. The SQL moves the engine tables,
including migration history, into the game schema in one transaction. It
leaves unrelated tables and database ownership unchanged. Run it **once**:
it refuses to adopt an existing role. If the original administrator is named
`undershell_game`, rename that login using a separate administrator connection
and update `POSTGRES_USER` before upgrading. Do not remove the volume.

After upgrading, rotate the old administrator password with `psql`'s
`\password` command and update `.env`; changing `.env` alone does not rotate
a password on an initialized volume.

## Configuration

Runtime paths and listener settings are configured with environment variables:

| Variable | Default | Purpose |
|---|---|---|
| `SSH_LISTEN_ADDR` | `:2222` | SSH listener address |
| `SSH_HOST_KEY_PATH` | `./data/ssh_host_ed25519` | Persistent server host key |
| `SSH_MAX_CONNECTIONS` | `128` | Maximum concurrent pre-authenticated and authenticated TCP connections |
| `SSH_MAX_CONNECTIONS_PER_IP` | `2` | Maximum concurrent TCP connections from one source IP |
| `SSH_MAX_SESSIONS` | `64` | Maximum SSH session channels across all connections, including channels that have not started a game |
| `SSH_HANDSHAKES_PER_MINUTE_PER_IP` | `30` | Raw SSH connection attempts allowed per source IP per minute |
| `SSH_REGISTRATIONS_PER_HOUR_PER_IP` | `5` | New-character flows allowed per source IP per hour |
| `DATABASE_URL` | unset | `postgres://` or `postgresql://` URL; takes precedence over `DATABASE_PATH`. Empty or invalid values stop startup without opening SQLite. |
| `DATABASE_PATH` | `./data/game.db` | SQLite filesystem path; used only when `DATABASE_URL` is unset. |
| `GAME_CONFIG_PATH` | `./content/game.json` | Global game configuration |
| `AREAS_PATH` | `./content/areas` | Area definition directory |
| `OBJECTS_PATH` | `./content/objects` | Reusable map-object definition directory |
| `ITEMS_PATH` | `./content/items` | Item definition directory |
| `ENEMIES_PATH` | `./content/enemies` | Enemy definition directory |
| `QUESTS_PATH` | `./content/quests` | Quest definition directory |

SSH clients have 15 seconds to complete the handshake. After authentication,
the connection closes after 5 minutes without SSH traffic. Closing a session
channel releases its slot after game cleanup, even if the connection stays open.

Admission counters are retained in memory for monitoring integrations, while
rejected connections are logged immediately. Limits use the TCP peer address.
The handshake and registration limiters each track up to 1,024 distinct IPs.
If all slots in a limiter have unexpired windows, it rejects new IPs rather
than resetting another IP's quota. A slot becomes reusable when its fixed
window ends: one minute for handshakes, one hour for registrations. Further
attempts do not extend the window.
When deploying behind a proxy, use a TCP-aware rate-limiting proxy as the primary
edge defense and ensure its connection limits account for the fact that the game
sees the proxy as the peer; PROXY protocol addresses are not currently consumed
by UnderShell.

For example:

```sh
SSH_LISTEN_ADDR=:2022 \
DATABASE_PATH=./data/development.db \
GAME_CONFIG_PATH=./my-game/game.json \
AREAS_PATH=./my-game/areas \
OBJECTS_PATH=./my-game/objects \
ITEMS_PATH=./my-game/items \
ENEMIES_PATH=./my-game/enemies \
QUESTS_PATH=./my-game/quests \
make run
```

This makes it possible to run a custom game without modifying or replacing the
engine source.

## Persistence and identity

Local development uses `data/game.db`, while the Compose production deployment
uses PostgreSQL through `DATABASE_URL`. Both backends run the same Bun
migrations and repositories. Persistent state includes characters, roles,
positions, progression, inventories, equipment, gold, bans, and quests.

On upgrade, if two existing character names match under Unicode case folding
(`Σcout` and `ςcout`, for example), migration stops rather than merging accounts.
Back up the database, rename one of the reported characters by ID while the
server is stopped, then restart. Keep both characters' IDs and SSH keys intact.

The economic-constraints upgrade rejects invalid saved values: level must be
at least 1; experience, skill points, attack, defense, vitality, and gold must
be nonnegative; item stacks must contain at least one unit. On SQLite these
fields and the inventory revision must also be stored as integers. If startup
reports a violation, stop the server, back up the database, correct the
reported character row or inventory slot, and restart. The migration does
not round fractional gold, guess a stack count, or discard items.

The maximum character level is 1,000. XP beyond the cap is discarded; `/lvl`
rejects the whole grant if it would overshoot. If an imported or older save is
above level 1,000, only that character's login is refused. Back up the database
and review the reported character's progress before adjusting it; the server
does not silently lower a saved level or remove skill points.

The default runtime directory also contains `ssh_host_ed25519`, the SSH server
identity presented to clients. Back up the database and host key. Replacing the
host key causes returning clients to receive a host-identity warning.

Password authentication and SSH forwarding are disabled. The SHA-256
fingerprint of a client's public key identifies its character; the server never
receives or stores client private keys. A connection using the same character
key replaces the older session only when admitted. If the reconnect is
canceled or times out before admission, the original player stays online.
Reconnecting resumes the latest position and progression even if a save is
still in flight. A normal server shutdown waits for accepted saves and reports
an error if it cannot persist them.
`/exp` and `/lvl` wait for a save that includes the grant. If that save fails,
the grant is still applied in memory and the server retries the save. Check the
player's progress before repeating the command; a second grant is not a retry.
Inventory, gold, quest progress, and equipment bonuses follow the latest
committed change, even if an older terminal finishes a command after reconnect.
Disconnecting during login removes only that session, not a newer connection.
If a pickup loses its database acknowledgment, the server checks the unique
receipt written with the inventory credit. A credited item stays in inventory.
The drop returns to its original spot only after the server confirms it was not
credited. While the database is unreachable, the running world keeps an
uncertain drop off the ground and retries independently of the player's SSH
session. Ground drops do not survive a server restart.
Receipt rows are durable. If you need to prune `pickup_receipts`, do so only
with all game servers stopped and their database transactions finished.
Unclaimed drops expire after five minutes. Each area holds at most 128 ground
drops; when full, the oldest is removed to make room. A failed pickup returns
the item with a fresh five-minute lifetime.

If a session ends or is replaced after a potion is removed but before it heals
the player, the server refunds the potion without waiting for the old terminal.

## Staff commands

Commands can be entered in the running server's standard-input console or in
the in-game chat by an online character with the `moderator` or `admin` role.
Every command must begin with `/`.

| Command | Effect |
|---|---|
| `/exp <amount> [player]` | Grant experience |
| `/lvl <amount> [player]` | Grant levels and their skill points |
| `/item <item> <quantity> [player]` | Add an item to the inventory |
| `/tp <area> [player]` | Move a player to an area's spawn |
| `/tpTo <destination-player> [player]` | Move a player to another player |
| `/promote <player> [moderator\|admin]` | Promote a player to moderator or admin; admin-only |
| `/kick <player>` | Disconnect an online player |
| `/ban <player>` | Permanently ban an account; admin-only |
| `/unban <player>` | Remove a permanent account ban; admin-only |
| `/m <message>` | Broadcast a yellow Server message |
| `/maintenance <on\|off>` | Allow new connections from staff only |

The final `player` argument can be omitted in chat, in which case the command
targets its sender. It is required in the server console. Character names use
the same Unicode case-insensitive match at registration and in commands. Area
and item names are also case-insensitive. Quote names containing spaces:

```text
/item "Health Potion" 5 "Doug M"
/tp "Crystal Grotto" "Doug M"
```

Item and area IDs can be used instead of their display names. Moderators can
run the gameplay commands and `/kick`, but cannot kick administrators. Only
administrators and the trusted server console can use `/promote`, `/ban`, and
`/unban`. Both staff roles and the console can use `/m`; announcements appear
in every player's chat as a fully yellow `Server` line.

`/promote <player>` promotes to moderator by default. Pass `admin` explicitly
to promote a user or moderator to administrator.

Both staff roles and the console can toggle maintenance mode. Enabling it keeps
current sessions connected but refuses new user and character-creation
sessions. Moderator and administrator accounts can still connect. Maintenance
mode is runtime state and starts disabled after a server restart.

Bans are stored against the character account identified by its SSH key and
survive disconnects and server restarts. `/ban` and `/unban` accept offline
character names; the other player-targeting commands require their target to
be online. A ban also applies to a login already in progress.
