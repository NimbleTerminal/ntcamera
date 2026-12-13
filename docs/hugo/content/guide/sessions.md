---
title: "Sessions, state and failures"
weight: 70
---

# Sessions, state and failures

A `Session` controls one native camera for its lifetime. To use a different camera, close the session and start another.

To test a program's session code where there is no camera, `StartSyntheticSession` starts a session on a test pattern drawn in the program, on any platform, WebAssembly included. It is used only when a program asks for it. `session.Synthetic()` can then interrupt it, end the interruption and fail it, so the program's handling of each is tested too. See [A synthetic camera for testing](../ios/#a-synthetic-camera-for-testing).

## Controls

| Call | Effect |
| --- | --- |
| `session.Pause()` | Stops capture and frees the capture buffers. The mode is kept. A `Paused` status sent in answer means the camera is off. See [State](#state). |
| `session.Play()` | Starts capture again. After `Pause`, or `Stop` and `Reconfigure`, it loads the mode afresh in a new generation, so no frame from before is delivered after it. See [Frames from before a pause](#frames-from-before-a-pause). |
| `session.Stop()` | Unloads the mode. The worker keeps its camera for another request. It starts a new generation, and `Idle` for it means the camera is off. |
| `session.Resize(w, h)` | Changes the bounds on delivered frames. |
| `session.Reconfigure(format, w, h)` | Selects another capture mode on the same camera. |
| `session.Close()` | Ends the worker and releases the camera. |

## Changing the mode

```go
if err := session.Reconfigure("UYVY", 1280, 720); err != nil {
	// The request was invalid. The current stream is still running.
}
```

- An invalid format or size returns an error at once and leaves the stream running.
- A mode the driver rejects stops capture, and the failure arrives in the status callback. Submit a mode that works to recover.
- **`Reconfigure` never turns the camera on.** After `Pause` or `Stop`, the new mode loads paused, and `Play` starts it.

Each request starts a new generation. Frames and statuses carry `Gen`, so discard any whose `Gen` is not `session.Gen()` after a change. Read `session.Gen()` when the frame is used rather than saving it once: `Play` after `Pause` starts a new generation too, so a saved one drops every frame after the first pause.

## Frames from before a pause

A frame can be on its way when `Pause` is called. The worker sends one frame at a time and handles a command only once the frame it is sending has been read, so a frame callback that takes 150 ms can hold back a frame taken before the `Pause` for that long. `Play` therefore loads the paused mode afresh, as `Reconfigure` to the same mode would, which starts a new generation. A frame taken before the worker handled the `Pause` carries the generation from before the `Play`.

- **`FrameInto` never returns it.** From the moment `Pause` returns, `FrameInto` returns no frame until one of the new generation arrives.
- **The frame callback does not receive it**, nor any frame that arrives while the session is paused or stopped. The session checks each frame as it arrives, just before calling the callback, so a frame that passed the check before `Pause` returned can still reach the callback afterwards. To rule that one out, compare each frame's `Gen` with `session.Gen()` where the frame is shown, not only where it is received.
- **Every native backend.** This covers iOS and iPadOS and the synthetic camera, which run in the program's process, and the Linux and macOS workers in their own process. It is checked by tests on a Mac with stand-in and synthetic cameras in the test's process, and with cameras at `9898dd5`: on an iPhone 17 Pro Max and an iPad Pro 13-inch (M5), in the app's process, and with a MacBook Pro's built-in camera through the macOS worker in its own process. Those checks hold a frame in the frame callback across `Pause` and `Play` and judge what follows by generation, and by picture, comparing hashes with the pictures from the second before the `Pause`; in each run one or two frames taken between the held frame and the first after `Play` did not reach the callback, so a frame was on its way across the `Pause` and `Play`. The Linux worker has not run it with a camera or in its own process, so there it rests on the tests and on reading the code. See [Limits](../limits/#not-checked). `Play` sends the same open request that `Reconfigure` sends, which every worker handles, so a worker built before this change behaves the same. A program built against an earlier ntcamera keeps the earlier behaviour with any worker.
- **What it does not cover.** An interruption is not a command and starts no generation, so the frame taken just before iOS interrupted the camera can still arrive after `session.Interruption()` reports the interruption. Frames carry no capture time.

The browser has nothing on its way. `Frame`, `FrameInto` and `Next` copy the video's current picture when they are called. `Pause` detaches the stream and clears the canvas they read through, and `Resume` returns once the new stream has a picture.

To test a program's own handling, `session.Synthetic().HoldFrame(ctx)` holds the synthetic camera's next frame on its way. Hold one, call `Pause` and `Play`, call the returned `release`, and check that nothing of the old generation is shown.

## State

`session.State()` returns what the worker last reported. Use it for a camera indicator. It, `session.Failure()` and `session.Interruption()` never wait for a `Pause`, `Play`, `Stop` or `Reconfigure` under way on another goroutine, however long the worker takes to read it, so a frame loop can call them every frame.

| State | Meaning |
| --- | --- |
| `Playing` | The camera is capturing. |
| `Paused`, `Idle` | The camera is off. |
| `Loading` | A request is in flight, or AVFoundation is waiting for the user to answer the permission prompt. |
| `Failed` | Capture failed. `session.Failure()` says why. |

`State` reads `Loading` from each new request until the worker answers, because the camera may be on in between. A new request is `StartSession`, `Reconfigure`, `Stop`, or a `Play` that turns the camera on again, and each starts a new generation. `Pause`, and `Play` on a playing session, keep the generation. An indicator that treats `Loading` as possibly on is never wrong in the unsafe direction.

The worker sends a status when the state changes, and always one for a new generation. Within a generation nothing turns the camera on again after it has been paused, because `Play` after `Pause` starts a new generation. So a `Paused` status whose `Gen` is `session.Gen()`, which is what `State()` then reads, means the camera is off, whether it answers a `Pause` or a mode loaded paused. `Idle` with the `Gen` of a `Stop` means the same. A session that has failed stays `Failed` through `Pause`, and through a `Play` with no `Pause` before it, keeping the failure that stopped it; `Pause` and `Play`, or `Reconfigure`, start it again.

## Failures

`session.Failure()` returns the reason for a failed session as an error. Inside the status callback, `ntcamera.StatusError(status)` does the same for the status in hand.

| Error | When |
| --- | --- |
| `ErrPermissionDenied` | The operating system refused the camera, or on iOS and iPadOS the camera is restricted. On Linux this comes back from `StartSession` directly, because the host opens the device. |
| `ErrPermissionTimeout` | The user did not answer the macOS or iOS permission prompt within one minute. |
| `ErrDeviceUnavailable` | The camera is missing, busy, or was unplugged. |

```go
onStatus := func(s ntmediabox.Status) {
	if err := ntcamera.StatusError(s); err != nil {
		switch {
		case errors.Is(err, ntcamera.ErrPermissionDenied):
			// Explain how to grant camera access.
		case errors.Is(err, ntcamera.ErrDeviceUnavailable):
			// Offer to pick another camera.
		}
	}
}
```

A worker that dies closes `session.Dead()`, and the session then reads `Failed`.
