# /// script
# requires-python = ">=3.11"
# dependencies = ["pexpect==4.9.0", "pyte==0.8.2"]
# ///
"""Build the current game, play the demo over local SSH, and publish its frames."""

import html
import json
import os
import re
import signal
import subprocess
import sys
import time
from contextlib import contextmanager
from itertools import groupby
from pathlib import Path
from tempfile import TemporaryDirectory

import pexpect
import pyte
from pyte import graphics

WIDTH, HEIGHT = 76, 24
POSITION = re.compile(r"\((\d+), (\d+)\)")
WELCOME = "Character name:"


class Player:
    def __init__(self, name, ssh, spawn):
        self.name = name
        self.ssh = ssh
        self.spawn = spawn
        self.next_move_at = 0.0
        self.screen = pyte.Screen(WIDTH, HEIGHT)
        self.stream = pyte.ByteStream(self.screen)

    def _read(self, timeout):
        try:
            data = self.ssh.read_nonblocking(65536, timeout=timeout)
        except pexpect.TIMEOUT:
            return
        except pexpect.EOF as exc:
            raise RuntimeError(f"{self.name}: SSH disconnected\n{self.text()}") from exc
        self.stream.feed(data)

    def text(self):
        return "\n".join(self.screen.display)

    def see(self, seconds):
        deadline = time.monotonic() + seconds
        while (remaining := deadline - time.monotonic()) > 0:
            self._read(remaining)

    def key(self, text, delay=0.10):
        self.ssh.send(text.encode("utf-8"))
        self.see(delay)

    def _until(self, predicate, description, timeout):
        deadline = time.monotonic() + timeout
        while not predicate():
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise RuntimeError(f"{self.name}: timed out waiting for {description}\n{self.text()}")
            self._read(remaining)

    def wait(self, text, timeout=5):
        self._until(lambda: text in self.text(), repr(text), timeout)

    def join(self, name):
        self.wait(WELCOME)
        self.key(name)
        self.enter_world()

    def enter_world(self):
        self.key("\r", delay=0)
        # The playing UI can show (0, 0) before the first world snapshot arrives.
        self._wait_position(self.spawn, timeout=5)

    def _position_match(self):
        header = self.screen.buffer[0]
        return POSITION.search("".join(header[x].data for x in range(WIDTH)))

    def pos(self):
        match = self._position_match()
        if not match:
            raise RuntimeError(f"{self.name}: no position in game header\n{self.text()}")
        return tuple(map(int, match.groups()))

    def _wait_position(self, destination, timeout):
        self._until(
            lambda: (match := self._position_match())
            and tuple(map(int, match.groups())) == destination,
            f"position {destination}", timeout,
        )

    def move(self, x, y):
        for axis, target, backward, forward in [(0, x, "a", "d"), (1, y, "w", "s")]:
            position = self.pos()
            for _ in range(abs(target - position[axis])):
                step = 1 if target > position[axis] else -1
                expected = list(position)
                expected[axis] += step
                destination = tuple(expected)
                self.see(self.next_move_at - time.monotonic())
                self.key(forward if step > 0 else backward, delay=0)
                self._wait_position(destination, timeout=1.5)
                # Start the cooldown at acknowledgment, not when the key was sent.
                self.next_move_at = time.monotonic() + 0.13
                position = destination


class Game:
    def __init__(self, directory, port, spawn):
        self.directory = directory
        self.port = port
        self.spawn = spawn
        self.keys = {}

    @contextmanager
    def player(self, name):
        # The same identity reconnects with the same key, but never across servers.
        if name not in self.keys:
            key = f"player-{len(self.keys)}"
            subprocess.run(
                ["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key],
                cwd=self.directory, stdin=subprocess.DEVNULL, check=True, timeout=10,
            )
            self.keys[name] = key
        args = [
            "-F", "/dev/null", "-tt", "-e", "none",
            "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
            "-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=known_hosts",
            "-o", "GlobalKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
            "-o", "ConnectTimeout=5", "-i", self.keys[name], "-p", str(self.port),
            "demo@127.0.0.1",
        ]
        ssh = pexpect.spawn(
            "ssh", args, cwd=str(self.directory), dimensions=(HEIGHT, WIDTH), echo=False,
            env={"PATH": os.environ.get("PATH", os.defpath), "TERM": "xterm-256color"},
        )
        try:
            ssh.delaybeforesend = None
            player = Player(name, ssh, self.spawn)
            player._until(
                lambda: WELCOME in player.text() or player._position_match(),
                "name entry or resumed game", 8,
            )
            player.see(0.10)  # Finish painting the opening screen before the first still.
            yield player
            # Close through the game's normal quit path before a possible reconnect.
            ssh.send(b"\x03")
            ssh.expect(pexpect.EOF, timeout=5)
        finally:
            ssh.close(force=True)


def wait_for_listener(process, log_path):
    # Port zero lets the kernel choose a free port without a check/bind race.
    deadline = time.monotonic() + 10
    with log_path.open(encoding="utf-8") as reader:
        while time.monotonic() < deadline:
            for line in reader:
                match = re.search(r'msg="SSH RPG listening" addr=127\.0\.0\.1:(\d+)', line)
                if match:
                    return int(match[1])
            if process.poll() is not None:
                raise RuntimeError(f"game exited before listening (status {process.returncode})")
            time.sleep(0.025)
    raise RuntimeError("game did not announce a loopback listener within 10 seconds")


def stop_server(process):
    if process.poll() is not None:
        raise RuntimeError(f"game exited early (status {process.returncode})")
    process.terminate()
    try:
        status = process.wait(timeout=8)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=3)
        raise RuntimeError("game did not shut down within 8 seconds") from None
    if status:
        raise RuntimeError(f"game shutdown failed (status {status})")


# pyte stores 24-bit / indexed colors as hex, but names the base ANSI colors.
ANSI_COLORS = {}
for names, base, offset in (
    (graphics.FG_ANSI, 30, 0), (graphics.BG_ANSI, 40, 0),
    (graphics.FG_AIXTERM, 90, 8), (graphics.BG_AIXTERM, 100, 8),
):
    for i in range(8):
        ANSI_COLORS[names[base + i]] = graphics.FG_BG_256[offset + i]


def cell_style(cell):
    def color(value, default):
        return default if value == "default" else "#" + ANSI_COLORS.get(value, value)

    fg = color(cell.fg, None)
    bg = color(cell.bg, None)
    if cell.reverse:
        fg, bg = bg or "#0d1214", fg or "#e5e6df"
    rules = []
    if fg:
        rules.append("color:" + fg)
    if bg:
        rules.append("background-color:" + bg)
    if cell.bold:
        rules.append("font-weight:bold")
    if cell.italics:
        rules.append("font-style:italic")
    lines = []
    if cell.underscore:
        lines.append("underline")
    if cell.strikethrough:
        lines.append("line-through")
    if lines:
        rules.append("text-decoration:" + " ".join(lines))
    return ";".join(rules)


class Studio:
    def __init__(self, root, work):
        self.root = root
        self.work = work
        self.binary = work / "undershell"
        self.styles = {}
        self.rows = {}
        self.frames = {}

    @contextmanager
    def server(self, area_id, x, y):
        with TemporaryDirectory(dir=self.work) as tmp:
            directory = Path(tmp)
            content = self.root / "content"
            settings = json.loads((content / "game.json").read_text(encoding="utf-8"))
            settings["default_spawn"].update(area_id=area_id, x=x, y=y)
            config = directory / "game.json"
            config.write_text(json.dumps(settings), encoding="utf-8")
            # Do not inherit DATABASE_URL, SSH_*, or any other application configuration.
            env = {
                "SSH_LISTEN_ADDR": "127.0.0.1:0",
                "SSH_MAX_CONNECTIONS_PER_IP": "3",  # Wren, Fern, and Moss share loopback.
                "SSH_HOST_KEY_PATH": str(directory / "host_key"),
                "DATABASE_PATH": str(directory / "game.db"),
                "GAME_CONFIG_PATH": str(config),
                **{name.upper() + "_PATH": str(content / name)
                   for name in ("areas", "objects", "items", "enemies", "quests")},
            }
            log_path = directory / "server.log"
            with log_path.open("wb") as log:
                process = subprocess.Popen(
                    [self.binary], env=env, cwd=directory, stdin=subprocess.DEVNULL,
                    stdout=log, stderr=subprocess.STDOUT,
                )
                try:
                    try:
                        yield Game(directory, wait_for_listener(process, log_path), (x, y))
                    finally:
                        stop_server(process)
                except Exception as exc:
                    exc.add_note(f"Server at {area_id} ({x}, {y}):\n{log_path.read_text(errors='replace')[-4000:]}")
                    raise

    def frame(self, key, player):
        if key in self.frames:
            raise ValueError(f"duplicate capture frame: {key}")
        screen = player.screen
        if (screen.columns, screen.lines) != (WIDTH, HEIGHT) or not player.text().strip():
            raise ValueError(f"{key}: expected a nonempty {WIDTH}×{HEIGHT} terminal")
        indices = []
        for y in range(HEIGHT):
            cells = (screen.buffer[y][x] for x in range(WIDTH))
            spans = []
            # Keep background colors on blanks; a wide glyph's continuation cell is empty.
            for _, run in groupby(cells, key=lambda cell: cell[1:]):
                first = next(run)
                text = html.escape(first.data + "".join(cell.data for cell in run))
                style = cell_style(first)
                if style:
                    index = self.styles.setdefault(style, len(self.styles))
                    text = f'<span class="tty-{index}">{text}</span>'
                spans.append(text)
            row = "".join(spans)
            indices.append(self.rows.setdefault(row, len(self.rows)))
        self.frames[key] = indices

    def publish(self, path):
        css = "\n".join(f".tty-{index}{{{style}}}" for style, index in self.styles.items())
        capture = {"css": css, "rows": list(self.rows), "frames": self.frames}
        path.parent.mkdir(parents=True, exist_ok=True)
        with TemporaryDirectory(dir=path.parent) as tmp:
            staged = Path(tmp) / path.name
            with staged.open("w", encoding="utf-8") as out:
                out.write("const terminalCapture = ")
                json.dump(capture, out, ensure_ascii=False, separators=(",", ":"))
                out.write(";\n")
            staged.replace(path)


def main():
    sys.dont_write_bytecode = True
    from town_scene import record_town
    from meadow_scene import record_meadow

    root = Path(__file__).resolve().parents[1]
    with TemporaryDirectory(prefix="undershell-capture-") as tmp:
        studio = Studio(root, Path(tmp))
        subprocess.run(
            ["go", "build", "-buildvcs=false", "-o", studio.binary, "./src"],
            cwd=root, check=True,
        )
        for record in (record_town, record_meadow):
            before = len(studio.frames)
            record(studio)
            if len(studio.frames) == before:
                raise RuntimeError(f"{record.__name__} did not capture any frames")
        destination = root / "demo" / "out" / "capture.js"
        studio.publish(destination)
        print(f"Captured {len(studio.frames)} gameplay frames to {destination.relative_to(root)}")


def terminate(signum, _frame):
    # Unwind active SSH sessions, the server, and their temporary directories.
    raise SystemExit(128 + signum)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, terminate)
    main()
