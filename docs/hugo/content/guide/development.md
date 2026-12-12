---
title: "Development"
weight: 120
---

# Development

Working on ntcamera itself. You need Go 1.26 or later and [Task](https://taskfile.dev). The browser tests also need Node.

```sh
git clone --recurse-submodules https://github.com/NimbleTerminal/ntcamera
cd ntcamera
task ci
```

The submodule is the guide's theme. Without it everything but the guide builds.

## Layout

| Path | What it is |
| --- | --- |
| `*.go` at the root | The native package: sessions, discovery, the worker's protocol side |
| `browser/` | The browser package. Standard library only. |
| `internal/v4l2/` | Linux capture |
| `internal/avfoundation/` | macOS and iOS capture, in Swift |
| `cmd/ntcamera-worker/` | The confined worker |
| `cmd/ntcamera/` | The terminal picker, a module of its own |
| `examples/cameralab/` | Camera Lab, a module of its own |
| `examples/camerapage/` | The camera page and its development server |
| `docs/hugo/` | This guide |

## Checks

| Command | What it runs |
| --- | --- |
| `task ci` | Formatting, vet, every test, and portable builds. macOS hosts also link the iOS device and simulator tests |
| `task test` | The native tests with the race detector |
| `task fuzz FUZZTIME=30s` | Exercise mode selection and V4L2 driver-grid clipping for 30 seconds, without a camera |
| `task test-wasm` | The browser tests, under Node with a mock browser |
| `task test-linux-camera MODE=video0.YUYV.640x480` | Two frames from a real Linux camera through the confined worker |
| `task test-linux-pause -- -device video0` | Camera Lab's `-check-pause` with a real Linux camera through the confined worker in its own process: `Pause`, two seconds paused and `Play`, then `Pause` and `Play` with a frame held across them; no frame of an older generation, nor a picture from before the `Pause`, after either `Play`. Turns the camera on. Not yet run. |
| `task test-macos-worker` | The signed macOS worker under the sandbox, with capture paused, and the camera permission read without a prompt |
| `task test-macos-camera` | Two frames from a Mac's camera. Turns the camera on. |
| `task test-macos-pause` | The same `-check-pause` with a Mac's camera through the confined worker. Turns the camera on. Not yet run. See [macOS](../macos/#check-it). |
| `task ios-bridge SDK=iphonesimulator` | Builds only the iOS Swift capture bridge for that SDK into `bin/ios/` and prints its path. No camera, no signing. |
| `task test-ios-simulator` | The iOS checks inside a UIKit app in a new iPad Simulator, once for each camera permission, then deletes the Simulator. Needs no device or signing. |

The default tests need no camera. They use an in-memory connection for the native side and a mock media stream for the browser. Live camera checks are opt-in. The [iOS guide](../ios/) describes device and simulator builds and the foreground hardware tests.

The Linux-only code is cross-compiled and vetted on other systems, but its tests run only on Linux.

## The guide

The guide is a [Hugo](https://gohugo.io) site. It needs the extended build of Hugo.

```sh
task docs:hugo:serve   # edit with live reload
task docs:hugo:build   # build into docs/hugo/public
task site              # Camera Lab, the camera page and the guide, as published
```

`task site` builds into `bin/site`: Camera Lab at the root, the camera page at `/page/`, and the guide at `/docs/`. A workflow publishes that to GitHub Pages on each push to `main`.

## Releases

Versions are tags on `main`, and [`CHANGELOG.md`](https://github.com/NimbleTerminal/ntcamera/blob/main/CHANGELOG.md) describes each. `task package-linux` builds the Linux archive for a release.
