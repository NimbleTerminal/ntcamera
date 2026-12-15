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

The worker sends at most 30 frames a second and always the newest: when the camera produces frames faster than they are read, the older ones are skipped. A frame carries `Gen`, which changes with each new request, including a `Play` that turns the camera on again, and `Seq`, which counts frames within it. Neither is a capture time. A session delivers no frame from before a `Pause` once the `Play` that follows has returned; see [Frames from before a pause](../sessions/#frames-from-before-a-pause).

## FrameInto: the newest frame, into your picture

A program that draws from its own loop can take frames there instead of from the callback. `session.FrameInto(dst)` copies the newest frame into a picture the program keeps, as the browser's `FrameInto` does, and reports whether there was a new one:

```go
session, err := ntcamera.StartSessionWithOptions(cfg, mode, opts, onStatus, nil)
// …
var picture image.RGBA
for range ticker.C { // the program's frame loop
	ok, err := session.FrameInto(&picture)
	switch {
	case err != nil:
		// io.EOF after Close; otherwise the session's Failure.
	case ok:
		draw(&picture) // picture.Bounds() is this frame's size
	}
}
```

- **Which frame.** The one the callback would get: fitted into the output box, turned with `Upright`, mirrored with `Mirror`, and no more often than `MaxFrameRate` allows. It returns `true` for a frame newer than the last one it returned.
- **When there is none.** It returns `false, nil` and leaves the picture alone when no newer frame has come (as while iOS has interrupted the camera), from `Pause` or `Stop` until `Play`, and whenever `State` is not `Playing`. After `Close` it returns `io.EOF`; once the session has failed, its `Failure()`. A nil picture is an error.
- **Never a frame from before `Pause`.** A frame unread when `Pause` returns is let go, and one that arrives while paused is not kept. One the capture code took before it handled the `Pause`, which reaches the session only after the `Play` that follows, carries the generation before that `Play` and is not kept either, on every native backend; nor does the frame callback receive it. See [Frames from before a pause](../sessions/#frames-from-before-a-pause). An interruption is not a command, so the frame taken just before one began can still be returned after `Interruption()` reports it.
- **Its first call returns `false`.** The session keeps frames for `FrameInto` only from its first call on, so a program that never calls it pays nothing for it.
- **The picture's memory.** It reuses the picture's memory when the picture looks as `image.NewRGBA` makes one, with bounds that start at the origin and packed rows covering exactly them, and the frame fits; otherwise, as for a `SubImage` cut from inside or at the bottom of its parent, it gives the picture new memory and never writes into the old. Go cannot tell whether a slice's memory is shared, so a picture that passes the check and still shares it is written through: a full-width bottom band whose bounds start at the origin, cut from a picture whose bounds start above it, or a picture built by hand over shared memory. Either way the picture's bounds become the frame's size from the origin, so the picture follows the frame as it changes size, as with `Upright` when the interface turns: a frame the same size as the last reuses the memory, and a larger one after a smaller takes new memory. A call allocates nothing for a frame that fits.
- **With the callback.** Both may be used at once. The session keeps each frame as a copy in memory of its own, reused from frame to frame, and `FrameInto` copies from there. Each frame still goes to the callback, which owns its picture as before. `Pause`, `Stop`, `Reconfigure` and `Close` zero the session's copy and let it go, so no earlier frame stays reachable from the session. A frame of an older generation that arrives after `Reconfigure`, `Stop` or a `Play` that turns the camera on again is not kept, nor is any frame after `Close`.
- **No new picture per frame without the callback.** With a nil callback, ntmediabox lends the session one picture for every frame, and the session clears it once it has handled each frame, kept or not. A session that takes frames only through `FrameInto` then allocates no memory the size of a frame for each. With a callback, each frame arrives as a new picture that the callback owns; `MaxFrameRate` reduces how many. Either way the message that carries a frame is written without a buffer of its own. Measured by a test on a synthetic 640×480 session, whose capture code runs in the program's process: without a callback, under a kilobyte allocated a frame of 1.2 MB, where ntmediabox v0.3.0 allocated two frame-sized buffers a frame. See [Limits](../limits/#not-supported).
- **Any goroutine.** It is safe from any goroutine, and like `State` it never waits for a `Pause`, `Play`, `Stop` or `Reconfigure` under way.

Checked by tests on a Mac with a stand-in camera that gives frames one at a time, and on the synthetic camera: the memory rules above, which match the browser's `FrameInto` case for case, pause, stop and a new mode, a frame taken before `Pause` and held inside the backend or behind a slow callback until `Play` has returned (served as iOS serves it, and as a Linux or macOS worker is, with no capture options, though in the test's process; each with and without `MaxFrameRate`, which for the worker the host applies as frames arrive), the same with a synthetic frame held by `HoldFrame`, a failure, both at once with a callback that changes its pictures, calls from several goroutines under the race detector, and `testing.AllocsPerRun` showing no allocation for a call that copies a frame into a picture it fits, with or without a callback, nor for a call that finds none. With cameras, the device checks at `9898dd5` judged `FrameInto` by picture after each `Play` on an iPhone 17 Pro Max and an iPad Pro 13-inch (M5): it gave no picture from before the `Pause`, and none the frame callback had not got after `Play` (see [Frames from before a pause](../sessions/#frames-from-before-a-pause)). The same tests run as WebAssembly under Node, and the synthetic camera's, the held frame's among them, in the iOS Simulator and inside Camera Check on an iPhone 17 Pro Max and an iPad Pro 13-inch (M5), all at `9898dd5`.

## The simpler entry point

`ntcamera.Start` does the same as `StartSession` at the capture size and returns the underlying `*ntmediabox.Client`. Use it when the program speaks the media protocol itself. `StartSession` is the one to reach for otherwise: it adds state, typed failures and safe reconfiguration.
