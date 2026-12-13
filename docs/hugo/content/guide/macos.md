---
title: "macOS"
weight: 80
---

# macOS

Native capture on macOS is a development build. It works from a checkout of the repository, where the build script compiles and signs the worker. A plain `go build` of a program that imports `ntcamera` returns `ErrUnsupported` on macOS.

## Why it needs a build script

macOS gives the camera only to a signed program with the camera entitlement and a usage description. The worker is that program: a Go executable that links a small Swift AVFoundation library, signed inside an app bundle. The host stays pure Go and does not link Swift.

The script needs Go, the Swift compiler and SDK that `xcrun` selects, and `codesign`.

## Run it

```sh
task picker    # the terminal camera picker, in bin/NTCamera.app
task demo      # Camera Lab, in bin/CameraLab.app
```

Both build and sign the bundle, then start its terminal program in the current terminal.

The default signature is ad hoc, for local development. Set `MACOS_SIGN_IDENTITY` to sign with a specific identity.

## Cameras and modes

On macOS a `Mode` names a camera by its AVFoundation unique ID, or `default`, with the `BGRA` format:

```go
ntcamera.Mode{Device: "default", Format: "BGRA", Width: 640, Height: 480}
```

`ListDevices` returns camera names and unique IDs, and `ListModes` returns the discrete sizes each offers. Both run in the signed worker and leave the camera off.

## Permission

The worker asks for video authorization on the first capture. While the prompt is open the session reads `Loading`. To ask before capture, call `RequestPermission(ctx)`, and to read the answer without asking, `CameraPermission()`. Both run the worker beside the host, as `ListDevices` does, and never start capture. See [Asking before the camera is needed](../permissions/#asking-before-the-camera-is-needed).

- `Pause` or `Stop` during the prompt cancels the pending capture. A grant that arrives later takes effect only on the next `Play` or request.
- A refusal reports `ErrPermissionDenied`, and an unanswered prompt `ErrPermissionTimeout`.
- macOS attributes the request to an app. When testing from a terminal, check which app the prompt names.

## Check it

```sh
task test-macos-worker   # the signed worker under the sandbox, with capture paused, and the camera permission read
task test-macos-camera   # asks for the camera and receives two frames
task test-macos-pause    # pauses and plays the camera and checks the new generation
```

The first lists cameras and never turns one on. The second turns the camera on briefly and discards the frames after checking their size.

The third runs Camera Lab with `-check-pause`, through the worker in its own process. It pauses and plays the camera twice:

- **A real stop and start.** It waits for frames, calls `Pause`, waits for `Paused`, stays paused for two seconds, and calls `Play`. It prints how long the first frame took after the session started and after `Play` returned, how long `Paused` and `Playing` took, and whether `State` read `Loading` before `Playing`.
- **A frame held across `Pause` and `Play`.** It holds a frame in the frame callback, so the worker is left sending the next one, taken before the `Pause`, and calls `Pause` and `Play` back to back. That frame reaches the session only after `Play` has returned, so this is the cycle in which an old frame could get through. It prints the held frame's number and the first after `Play`; a gap between them is a frame that was in flight and refused. If there is no gap, it says the race was not exercised in that run, without failing.

Before each `Pause` it keeps, in memory only, a hash of each picture from the last second, and compares the pictures after `Play` with them as well as their generations. It lets the stream run two seconds before the first, so frames a camera gives as a stream starts are not kept, and leaves flat pictures, whose sampled pixels are all the same, such as blank frames, out of the comparison, counting them. It fails, with one line that starts `FAIL`, if `Play` leaves `Gen` unchanged, if the frame callback gets a frame of another generation than the session's after `Play` returns, if no frame comes within 10 seconds of `Play`, or if a frame after `Play` is byte-identical to one from before the `Pause`. A camera that repeats frames before the `Pause`, or gives only flat ones, as with its lens covered or in the dark, makes the picture comparison say nothing, and the check says so, on the `PASS` line too, so keep the lens uncovered and the room lit. It prints counts and timings, never a picture or a hash, then a line that starts `PASS`. Pass `-- -device ID` for a camera other than the default. `task test-linux-pause` runs the same check with the Linux worker; that has not run yet (see [Limits](../limits/#not-checked)).

At commit `9898dd5`, on 2026-12-13, the maintainer ran `task test-macos-pause` on a MacBook Pro (Mac17,6) with macOS 27.2.1 (26B131), with Camera Lab signed ad hoc and the worker in its own process. AVFoundation's default camera was the built-in MacBook Pro camera, captured at 640×480 in BGRA. The camera permission had already been granted, and no prompt appeared. It passed:

- **Timings.** The first frame came 1.928 s after the session started. `Paused` arrived 31 ms after `Pause` returned. After `Play`, `State` read `Loading`, then `Playing` 33 ms later.
- **The real stop and start.** `Gen` went from 1 to 2. The first frame after `Play` came 1.335 s after it returned, of generation 2. None of the 31 frames after `Play` was of another generation, and none was byte-identical to the 29 pictures kept from before the `Pause`.
- **The held frame.** The held frame was number 149 and the first after `Play` number 151, so one frame taken between them did not reach the callback. `Gen` went from 2 to 3, and the first frame came 1.382 s after `Play`. None of the 29 frames after `Play` was of another generation or byte-identical to the 29 pictures from before the `Pause`.

The maintainer saw the camera's light come on, and did not watch whether it went out during the two-second pause. That the light goes out on `Pause` and comes back on `Play` is not checked.

## What is pending

Capture and consent have been checked with the development build. They have not been checked from a build signed for distribution, so do not ship native macOS capture to users on the strength of this release.
