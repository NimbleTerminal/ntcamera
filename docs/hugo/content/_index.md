---
title: "ntcamera"
type: docs
bookToC: false
---

# ntcamera

Live camera frames for Go applications. In a browser, a Go program compiled to WebAssembly asks for the user's camera and reads the picture locally. On Linux and macOS, capture runs in a confined worker process that sends RGBA frames to the host. On iPhone and iPad, a native app can capture through AVFoundation in its own process.

[**Try Camera Lab in your browser →**](https://nimbleterminal.github.io/ntcamera/) It is a Go terminal program compiled to WebAssembly, with GPU effects on a test signal or your camera. On a phone, open the [camera page](https://nimbleterminal.github.io/ntcamera/page/).

## A first look

In the browser:

```go
cam, err := browser.Open(ctx, browser.Options{Facing: browser.FacingUser, Width: 1280, Height: 720})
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
```

[Getting started](guide/getting-started/) turns that into a complete program, and shows the native equivalent.

## What it does

- **Browser capture** with `ntcamera/browser`, which imports only the Go standard library. Choose a front or rear camera, crop and mirror the picture, pause and resume it, and tell a denied permission from a missing camera.
- **Three ways to take a frame** in the browser: poll for the newest, wait for each one with its capture time, or describe the newest without copying it so a renderer can upload the video to a GPU texture.
- **[iPhone and iPad capture](guide/ios/)** in a native arm64 app through AVFoundation.
- **Desktop native capture** on Linux amd64 and arm64 through V4L2, and on macOS through AVFoundation in a signed development build. The worker that touches the camera is confined by [ntconfine](https://github.com/NimbleTerminal/ntconfine).
- **Sessions** that report whether the camera is on, why it failed, and that never turn a paused camera back on by themselves.
- **Programs**: a terminal camera picker, Camera Lab, and a plain page for trying a phone's camera.

## Where to look

- **[Guide](guide/)**: from a first program through frames, the picture, phones and native capture.
- **[Programs](guide/programs/)**: the picker, Camera Lab and the camera page, and how to run each.
- **API reference**: [`ntcamera`](https://pkg.go.dev/nimbleterminal.dev/ntcamera) and [`ntcamera/browser`](https://pkg.go.dev/nimbleterminal.dev/ntcamera/browser?GOOS=js&GOARCH=wasm) on pkg.go.dev.

## Source

ntcamera's own source is MIT-licensed, copyright Neomantra Corp. Native capture also uses ntmediabox and ntconfine, which have their own terms; see [Permissions and confinement](guide/permissions/#licenses). The source and issues are on [GitHub](https://github.com/NimbleTerminal/ntcamera).
