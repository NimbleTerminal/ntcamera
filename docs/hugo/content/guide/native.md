---
title: "Native capture"
weight: 60
---

# Native capture

On Linux and macOS, your program never opens the camera's pixels itself. It starts a small worker process that does, under a sandbox, and receives RGBA frames from it over a socket. A flaw in parsing a camera's output is then contained in a process that can read no files and reach no network.

| Target | Backend | Formats |
| --- | --- | --- |
| Linux amd64, arm64 | V4L2, in pure Go | Progressive YUYV and UYVY |
| macOS | AVFoundation, in a signed development build | BGRA. See [macOS](../macos/). |
| iOS arm64 | AVFoundation inside the app | BGRA. See [iOS and iPadOS](../ios/). |
| Windows | None yet. Use the browser. | |

On any other target, the native calls return `ErrUnsupported`.

## Linux executables

A host program ships with two more executables, built for the same platform:

```sh
CGO_ENABLED=0 go build -o ./bin/ntcamera-worker nimbleterminal.dev/ntcamera/cmd/ntcamera-worker
CGO_ENABLED=0 go build -o ./bin/ntconfine-stage nimbleterminal.dev/ntconfine/cmd/ntconfine-stage
```

- **`ntcamera-worker`** reads the camera and converts its pixels to RGBA.
- **`ntconfine-stage`** applies the sandbox and then becomes the worker.

Install both beside your program, or name them in `WorkerConfig`:

```go
cfg := ntcamera.WorkerConfig{
	WorkerPath: "/opt/app/libexec/ntcamera-worker",
	StagePath:  "/opt/app/libexec/ntconfine-stage",
}
```

An empty `WorkerConfig` finds them beside the host executable.

Build the stage from the same ntconfine version as the host. The stage rejects a request with fields it does not know, so an older stage refuses a newer host.

## Find a camera and a mode

```go
devices, err := ntcamera.ListDevices()
// devices[i].ID is "video0" on Linux; devices[i].Name is the system's name for it.

ranges, err := ntcamera.ListModes(ctx, cfg, devices[0].ID)
mode, ok := ntcamera.ChooseMode(devices[0].ID, ranges, image.Pt(640, 480))
```

- `ListDevices` lists candidate cameras without opening them. A Linux camera can also expose nodes that carry only metadata; `ListModes` checks that a node can capture.
- `Device.Position` says where a camera points: `PositionFront`, `PositionBack`, `PositionExternal`, or `PositionUnknown` where the system does not say. AVFoundation reports it on iOS, iPadOS and macOS. Every Linux camera reads `PositionUnknown`. `ntcamera.FindDevice(devices, ntcamera.PositionFront)` returns the first front camera. Keep `Name` for display: it changes with the device and the language.
- `ListModes` queries supported formats and sizes in a short-lived desktop worker or directly in the iOS app. It does not start capture.
- `ChooseMode` picks the supported size nearest a target.

A `Mode` is one camera and one exact capture format:

```go
ntcamera.Mode{Device: "video0", Format: "YUYV", Width: 640, Height: 480}
```

## Start capturing

`StartSession` requests the selected mode. The third argument bounds the delivered frames. The backend scales down to fit and never enlarges.

```go
session, err := ntcamera.StartSession(cfg, mode, image.Pt(320, 240), onStatus, onFrame)
if err != nil {
	return err
}
defer session.Close()
```

`StartSessionWithOptions` takes the box as `SessionOptions.Output`, with two more options. `Mirror` flips every frame left to right, on every platform. `Upright` turns iOS and iPadOS frames upright for the interface. Desktop cameras deliver upright frames already. See [iOS and iPadOS](../ios/#upright-and-mirrored-frames).

Three things to know about the callbacks:

- **They run on the connection's reader goroutine and must not block.** Hand frames to the rest of the program through a channel that holds one, or a slot that keeps the latest.
- **The mode is negotiated after `StartSession` returns.** A successful return means the request was sent. A camera that rejects the mode reports it in `onStatus`.
- **Watch `session.Dead()`.** It closes when the worker exits, and `session.Err()` then says why.

[Getting started](../getting-started/#a-native-program) has a complete loop. [Sessions, state and failures](../sessions/) covers controlling a running session.

## Delivery

The worker sends at most 30 frames a second and always the newest: when the camera produces frames faster than they are read, the older ones are skipped. A frame carries `Gen`, which changes with each new request, and `Seq`, which counts frames within it. Neither is a capture time.

## The simpler entry point

`ntcamera.Start` does the same as `StartSession` at the capture size and returns the underlying `*ntmediabox.Client`. Use it when the program speaks the media protocol itself. `StartSession` is the one to reach for otherwise: it adds state, typed failures and safe reconfiguration.
