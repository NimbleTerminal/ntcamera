---
title: "Sessions, state and failures"
weight: 70
---

# Sessions, state and failures

A `Session` controls one native camera for its lifetime. To use a different camera, close the session and start another.

## Controls

| Call | Effect |
| --- | --- |
| `session.Pause()` | Stops capture and frees the capture buffers. The mode is kept. Once `Paused` is reported, the camera is off. |
| `session.Play()` | Starts capture again. |
| `session.Stop()` | Unloads the mode. The worker keeps its camera for another request. Once `Idle` is reported, the camera is off. |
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

`session.State()` returns what the worker last reported. Use it for a camera indicator.

| State | Meaning |
| --- | --- |
| `Playing` | The camera is capturing. |
| `Paused`, `Idle` | The camera is off. |
| `Loading` | A request is in flight, or AVFoundation is waiting for the user to answer the permission prompt. |
| `Failed` | Capture failed. `session.Failure()` says why. |

`State` reads `Loading` from each new request until the worker answers, because the camera may be on in between. An indicator that treats `Loading` as possibly on is never wrong in the unsafe direction.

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
