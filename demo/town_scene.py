"""Play the Willowbrook scenes through the same SSH interface as a player."""

import json
import re
from contextlib import contextmanager


def _say(player, message):
    player.key("t")
    player.key(message)
    player.wait("> " + message)
    player.key("\r")


def _record_party(studio, town):
    landmarks = {obj["object_id"]: obj for obj in town["objects"]}
    campfire = landmarks["campfire"]
    x, y = campfire["x"], campfire["y"] + 4
    with studio.server(town["id"], x + 6, y) as game, game.player("Wren") as wren:
        wren.wait("Your SSH key has no character")
        studio.frame("welcome", wren)
        wren.key("Wren")
        wren.wait("Character name: Wren")
        studio.frame("named", wren)
        wren.enter_world()
        wren.move(x - 4, y)  # Leave room for both sprites beside the campfire.

        with game.player("Moss") as moss:
            moss.join("Moss")
            wren.wait("Nearby: Moss")
            wren.wait("○ Moss")
            studio.frame("together", wren)

            _say(moss, "Meadow next?")
            wren.wait("[Moss] Meadow next?")
            studio.frame("invite", wren)
            _say(wren, "Lead the way")
            moss.wait("[Wren] Lead the way")
            wren.wait("[Wren] Lead the way")
            studio.frame("reply", wren)


@contextmanager
def _approach(studio, area_id, npc, character, label, front_shot):
    # Show both nameplates before moving into interaction range from below.
    x, y = npc["x"] - 2, npc["y"]
    with studio.server(area_id, x, y + 4) as game, game.player(character) as player:
        player.join(character)
        player.wait(f"{npc['name']} [{label}]")
        studio.frame(front_shot, player)
        player.move(x, y + 2)
        player.key("e")
        yield player


def record_town(studio):
    area_file = studio.root / "content" / "areas" / "willowbrook.json"
    town = json.loads(area_file.read_text(encoding="utf-8"))
    npcs = {npc["name"]: npc for npc in town["npcs"]}
    _record_party(studio, town)

    with _approach(
        studio, town["id"], npcs["Mira"], "Moss", "Shop", "shopFront"
    ) as moss:
        moss.wait("Mira's Shop")
        moss.wait("> Minor Health Potion")
        balance = re.search(r"\[BUY\]\s+Gold: (\d+)", moss.text())
        potion = re.search(r"> Minor Health Potion +(\d+) gold", moss.text())
        if not balance or not potion:
            raise RuntimeError(f"Cannot read balance and potion price:\n{moss.text()}")
        remaining = int(balance[1]) - int(potion[1])
        studio.frame("shopStock", moss)
        moss.key("e")
        moss.wait("Bought Minor Health Potion.")
        moss.wait(f"[BUY]  Gold: {remaining}")
        studio.frame("shopBought", moss)

    with _approach(
        studio, town["id"], npcs["Orin"], "Wren", "Quest", "questFront"
    ) as wren:
        wren.wait("E/Space: accept quest")
        wren.wait("Slime Gel")
        studio.frame("questOffer", wren)
        wren.key("e")
        wren.wait("Quest accepted: Slime Supplies")
        studio.frame("questAccepted", wren)
        wren.key("j")
        wren.wait("QUEST JOURNAL")
        wren.wait("[ACTIVE]")
        wren.wait("> Slime Supplies")
        wren.wait("Objective: Slime Gel")
        wren.wait("In progress — 0 of ")
        studio.frame("questJournal", wren)
