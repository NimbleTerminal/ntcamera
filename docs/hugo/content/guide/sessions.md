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
| `session.Play()` | Starts capture again. |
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

Each request starts a new generation. Frames and statuses carry `Gen`, so discard any whose `Gen` is not `session.Gen()` after a change.

## State

`session.State()` returns what the worker last reported. Use it for a camera indicator. It, `session.Failure()` and `session.Interruption()` never wait for a `Pause`, `Play`, `Stop` or `Reconfigure` under way on another goroutine, however long the worker takes to read it, so a frame loop can call them every frame.

| State | Meaning |
| --- | --- |
| `Playing` | The camera is capturing. |
| `Paused`, `Idle` | The camera is off. |
| `Loading` | A request is in flight, or AVFoundation is waiting for the user to answer the permission prompt. |
| `Failed` | Capture failed. `session.Failure()` says why. |

`State` reads `Loading` from each new request until the worker answers, because the camera may be on in between. A new request is `StartSession`, `Reconfigure` or `Stop`, each of which starts a new generation. `Play` and `Pause` keep the generation. After `Play`, `State` keeps returning the last `Paused` until the worker reports `Playing`, and the camera may already be starting meanwhile. An indicator that treats `Loading`, and the moment after its own `Play`, as possibly on is never wrong in the unsafe direction.

The worker sends a status only when the state changes. A `Play` followed quickly by `Pause` may produce no status at all: no `Playing`, and no new `Paused`. A `Paused` status answers a `Pause` when `Playing` was seen after the last `Play`. To be sure a pause has taken effect, use `Stop`: its `Idle` comes with a new generation. `Reconfigure` then loads the mode paused and `Play` starts it.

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
