"""Film a riverbank walk and fight on a fresh Green Meadow server."""

import re
from itertools import count

# This meadow spawn straddles the river. The two halves are open ground;
# slimes cannot leave their half, even when chasing a player across the water.
_NORTH = range(34, 40)
_SOUTH = range(44, 54)
_LABEL = re.compile(r"Slime.\[\d+/\d+\]")
_FEET = re.compile(re.escape("(o_o)"))


def _fail(wren, reason):
    raise RuntimeError(f"Meadow capture: {reason}\n{wren.text()}")


def _slimes(wren, bank):
    """Read world positions from visible nameplates or feet, not the game state."""
    rows = wren.screen.display
    for row, line in enumerate(rows):
        marker = re.search(r"@.Wren", line)
        if marker:
            # Player name is centered three cells above the player's feet.
            center_x, feet_y = marker.start() + 3, row + 3
            break
    else:
        _fail(wren, "cannot locate Wren's map marker")

    x, y = wren.pos()
    targets = set()
    for row, line in enumerate(rows):
        # Slime labels sit two rows above their feet. Either can be obscured
        # by a character, another slime, the event panel, or a viewport edge.
        for pattern, dy in ((_LABEL, 2), (_FEET, 0)):
            for match in pattern.finditer(line):
                tx = x + match.start() + len(match[0]) // 2 - center_x
                ty = y + row + dy - feet_y
                if 78 <= tx < 120 and ty in bank:
                    targets.add((tx, ty))
    return targets


def _distance(a, b):
    # The game's attack box extends two cells on each axis (including diagonals).
    return max(abs(a[0] - b[0]), abs(a[1] - b[1]))


def _nearest(wren, targets):
    position = wren.pos()
    return min(targets, key=lambda t: (_distance(position, t), t))


def _walk(wren, destination, stride):
    """Yield camera positions after verified movement along an open corridor."""
    x, y = wren.pos()
    tx, ty = destination
    while (x, y) != destination:
        if x != tx:
            x += max(-stride, min(tx - x, stride))
        else:
            y += max(-stride, min(ty - y, stride))
        wren.move(x, y)
        if wren.pos() != (x, y):
            _fail(wren, f"did not reach ({x}, {y}) on the way to {destination}")
        yield x, y


def _fight(studio, wren, bank, targets):
    frames = count()

    def frame():
        studio.frame(f"battle{next(frames)}", wren)

    frame()
    target = _nearest(wren, targets)
    swings = 0
    for _ in range(64):
        x, y = wren.pos()
        tx, ty = target
        in_range = _distance((x, y), target) <= 2
        if in_range:
            # The player is drawn over enemies at melee range. Finish a volley
            # even if Wren's body now hides the slime we closed in on.
            for _ in range(4):
                if swings >= 12:
                    _fail(wren, f"12 swings without a kill; last target {target}")
                swings += 1
                wren.key("x", delay=0.06)
                frame()  # Capture the slash before its 90 ms animation advances.
                wren.see(0.18)
                if "Defeated Slime" in wren.text():
                    wren.wait("Gained ")
                    events = wren.text()
                    if "Defeated Slime" not in events or not re.search(r"Gained \d+ XP", events):
                        _fail(wren, "kill and XP events were not visible together")
                    studio.frame("victory", wren)
                    return
        elif abs(tx - x) > 2:
            wren.move(x + (1 if tx > x else -1), y)
            frame()
        else:
            wren.move(x, y + (1 if ty > y else -1))
            frame()

        if "You were defeated" in wren.text():
            _fail(wren, f"Wren was defeated pursuing {target}")
        visible = _slimes(wren, bank)
        # Don't abandon an adjacent, obscured enemy for a distant visible one.
        if visible and (in_range or _distance(wren.pos(), target) > 2):
            target = _nearest(wren, visible)
    _fail(wren, f"no confirmed slime kill after 64 actions; last target {target}")


def record_meadow(studio):
    with (
        studio.server("meadow", 79, 31) as game,
        game.player("Moss") as moss,
        game.player("Fern") as fern,
        game.player("Wren") as wren,
    ):
        for player, name, x in ((moss, "Moss", 80), (fern, "Fern", 92)):
            player.join(name)
            player.move(x, 27)
        wren.join("Wren")
        wren.wait("Moss")
        wren.wait("Fern")
        map_rows = "\n".join(wren.screen.display[1:-2])
        if not all(name in map_rows for name in ("Moss", "Fern")):
            _fail(wren, "both Moss and Fern must be visible on the riverbank")

        frames = count()

        def frame():
            studio.frame(f"meadow{next(frames)}", wren)

        frame()
        for _ in _walk(wren, (96, 31), 2):
            frame()

        # From here the entire north half of the spawn is in view. If all
        # three spawned south, cross at the bridge, scouting as we go.
        targets = _slimes(wren, _NORTH)
        if targets:
            return _fight(studio, wren, _NORTH, targets)
        for point in ((132, 31), (132, 49), (99, 49)):
            for _, y in _walk(wren, point, 4):
                frame()
                if 40 <= y < 44:
                    continue  # Still on the bridge; approach only from land.
                bank = _NORTH if y < 40 else _SOUTH
                targets = _slimes(wren, bank)
                if targets:
                    return _fight(studio, wren, bank, targets)
        _fail(wren, "no visible slime in either half of the riverbank spawn")
