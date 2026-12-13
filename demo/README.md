# Local gameplay demo

Build a 36-second MP4 from the current checkout. The capture script starts a
loopback SSH game with temporary databases and keys, then plays the town and
meadow scenes. It does not use the public server or your player data. If a scene
fails, rendering stops rather than using old footage.

## Build

On Linux or macOS, install the Go toolchain specified in [go.mod](../go.mod),
OpenSSH (`ssh` and `ssh-keygen`), [uv](https://docs.astral.sh/uv/), Node.js 22.12+
with npm, Chromium (or Chrome), and ffmpeg with H.264 and AAC encoding support.
From the repository root:

```sh
cd demo
npm ci --ignore-scripts
export FFMPEG_PATH="$(command -v ffmpeg)"
npm run render
```

These steps use system ffmpeg rather than downloading a binary from an npm
install hook. If TrailerKit cannot find Chromium, set `BROWSER_PATH` to the
browser executable. The finished video is `out/undershell-demo.mp4`.

## Preview and edit

From `demo/`, run `npm run capture`, then open `video.html` in a browser. Append
`?debug=1` to its URL to scrub the timeline. `npm run snap` takes a fresh
capture and writes the storyboard contact sheet to `out/sheet.png`.

The scripted player actions live in `town_scene.py` and `meadow_scene.py`;
`video.html` controls the cut, camera, and sound. Captures, preview frames, and
the MP4 stay in the Git-ignored `out/` directory.
