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

The third runs Camera Lab with `-check-pause`, through the worker in its own process. It waits for frames, calls `Pause`, waits for `Paused`, stays paused for two seconds, and calls `Play`. It prints how long the first frame took after the session started and after `Play` returned, how long `Paused` and `Playing` took, whether `State` read `Loading` before `Playing`, and the frames after `Play` by generation, then a line that starts `PASS`. It fails, with one line that starts `FAIL`, if `Play` leaves `Gen` unchanged, if the frame callback gets a frame of another generation than the session's after `Play` returns, or if no frame comes within 10 seconds of `Play`. It counts the frames and keeps none. Pass `-- -device ID` for a camera other than the default. It has not yet run; see [Limits](../limits/#not-checked). `task test-linux-pause` runs the same check with the Linux worker.

## What is pending

Capture and consent have been checked with the development build. They have not been checked from a build signed for distribution, so do not ship native macOS capture to users on the strength of this release.
