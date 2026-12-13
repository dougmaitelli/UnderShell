"""Regression tests for ordering of terminal snapshots and movement input."""

import unittest
from collections import deque
from unittest.mock import patch

import pexpect

from capture import Player


class Terminal:
    """A virtual clock and timed SSH output; no wall-clock sleeps."""

    def __init__(self):
        self.now = 0.0
        self.output = deque()
        self.sent = []

    def send(self, data):
        self.sent.append((self.now, data))

    def read_nonblocking(self, size, timeout):
        if self.output and self.output[0][0] <= self.now + timeout:
            at, data = self.output.popleft()
            self.now = max(at, self.now)
            return data
        self.now += timeout
        raise pexpect.TIMEOUT("no further output")


class PlayerTimingTests(unittest.TestCase):
    def setUp(self):
        self.tty = Terminal()
        self.player = Player("Wren", self.tty, spawn=(79, 31))
        clock = patch("capture.time.monotonic", side_effect=lambda: self.tty.now)
        clock.start()
        self.addCleanup(clock.stop)

    def test_enter_world_ignores_placeholder_position(self):
        self.tty.output.extend([
            (0.01, b"(0, 0)\r\nF1: help"),
            (0.30, b"\x1b[H(79, 31)"),
        ])
        self.player.enter_world()
        self.assertEqual(self.player.pos(), (79, 31))

    def test_separate_moves_allow_cooldown_after_delayed_ack(self):
        self.player.stream.feed(b"(79, 31)")
        self.tty.output.extend([
            (0.25, b"\x1b[H(79, 32)"),
            (0.50, b"\x1b[H(79, 33)"),
        ])
        self.player.move(79, 32)
        self.player.move(79, 33)
        self.assertEqual([key for _, key in self.tty.sent], [b"s", b"s"])
        # The game discards the next vertical key during its 100 ms cooldown.
        self.assertGreaterEqual(self.tty.sent[1][0], 0.25 + 0.10)


if __name__ == "__main__":
    unittest.main()
