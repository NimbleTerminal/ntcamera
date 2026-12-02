---
title: "Getting started"
weight: 10
---

# Getting started

ntcamera has two packages, and which one you import depends on where the program runs.

| Program runs | Import | What touches the camera |
| --- | --- | --- |
| In a browser, as Go compiled to WebAssembly | `nimbleterminal.dev/ntcamera/browser` | The browser, through `getUserMedia` |
| On Linux amd64 or arm64 | `nimbleterminal.dev/ntcamera` | A confined worker process, through V4L2 |
| On macOS | `nimbleterminal.dev/ntcamera` | A confined, signed worker process, through AVFoundation |
| In a native iPhone or iPad app | `nimbleterminal.dev/ntcamera` | AVFoundation inside the app. See [iOS and iPadOS](../ios/). |

Two rules hold in both:

- **The camera turns on only when you ask.** Opening, resuming and playing are explicit calls. Nothing turns a paused or stopped camera back on by itself.
- **Failures are values.** A denied permission, a missing camera and a lost stream are errors you test with `errors.Is`.

## Install

ntcamera is a Go module and needs Go 1.26 or later.

```sh
go get nimbleterminal.dev/ntcamera@latest
```

The `browser` package imports only the Go standard library. The native package also needs [ntmediabox](https://github.com/NimbleTerminal/ntmediabox) and [ntconfine](https://github.com/NimbleTerminal/ntconfine), which `go get` brings with it.

## A browser program

A browser offers the camera only to a secure origin: HTTPS, or `localhost`. Call `Open` from a goroutine started by something the user did, such as a click.

```go
//go:build js

package main

import (
	"context"
	"image"

	"nimbleterminal.dev/ntcamera/browser"
)

func show(ctx context.Context, draw func(*image.RGBA)) error {
	cam, err := browser.Open(ctx, browser.Options{
		Facing: browser.FacingUser,
		Width:  1280,
		Height: 720,
	})
	if err != nil {
		return err
	}
	defer cam.Close()

	for {
		s, err := cam.Next(ctx)
		if err != nil {
			return err
		}
		draw(s.Image)
	}
}
```

`Open` returns once the first picture is ready. `Next` then waits for each frame the browser presents. `Close` turns the camera off.

Build it for the browser:

```sh
GOOS=js GOARCH=wasm go build -o app.wasm .
```

Serve `app.wasm` beside Go's `wasm_exec.js` and a page that loads them. The [camera page](../programs/#the-camera-page) in this repository is a complete, small example of that.

Next: [Opening a browser camera](../browser-camera/).

## A native program

Native capture needs two more executables beside your program: the worker that reads the camera and the stage that confines it. On Linux:

```sh
CGO_ENABLED=0 go build -o ./bin/ntcamera-worker nimbleterminal.dev/ntcamera/cmd/ntcamera-worker
CGO_ENABLED=0 go build -o ./bin/ntconfine-stage nimbleterminal.dev/ntconfine/cmd/ntconfine-stage
```

Then find a camera, choose a mode it supports, and start a session:

```go
func watch(ctx context.Context, draw func(*image.RGBA)) error {
	devices, err := ntcamera.ListDevices()
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return ntcamera.ErrDeviceUnavailable
	}
	id := devices[0].ID
	ranges, err := ntcamera.ListModes(ctx, ntcamera.WorkerConfig{}, id)
	if err != nil {
		return err
	}
	mode, ok := ntcamera.ChooseMode(id, ranges, image.Pt(640, 480))
	if !ok {
		return ntcamera.ErrDeviceUnavailable
	}

	frames := make(chan ntmediabox.Frame, 1)
	session, err := ntcamera.StartSession(ntcamera.WorkerConfig{}, mode, image.Pt(640, 480), nil,
		func(f ntmediabox.Frame) {
			select {
			case frames <- f:
			default: // the reader is behind; drop this frame
			}
		})
	if err != nil {
		return err
	}
	defer session.Close()

	for {
		select {
		case f := <-frames:
			draw(f.Image)
		case <-session.Dead():
			return session.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
```

The frame callback runs on the connection's reader goroutine and must not block, so it hands frames to the program through a channel that holds one.

Next: [Native capture](../native/).
