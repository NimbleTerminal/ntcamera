---
title: "Opening a browser camera"
weight: 20
---

# Opening a browser camera

`ntcamera/browser` wraps the browser's camera for a Go program compiled to WebAssembly. It plays the camera in a video element that is not attached to the page, and hands you frames from it. It imports only the Go standard library.

## What a browser requires

- **A secure origin.** The page must be HTTPS or `localhost`. Anywhere else, `Open` returns `ErrInsecureContext`.
- **A user action.** Call `Open`, `Request` and `Resume` from something the user did, such as a click, and in a goroutine: they wait for the browser, and a `syscall/js` event handler must not block. Starting the goroutine from the handler keeps the click's user activation: see [User activation and goroutines](#user-activation-and-goroutines).
- **Permission.** The browser asks the user the first time. In a cross-origin iframe, the embedding page must also delegate the camera with `allow="camera"`.

## User activation and goroutines

A browser marks a page as activated for a short while after the user clicks, taps or presses a key. Some browser features need that, and a Go program can lose it by waiting in the wrong place. Go's wasm runtime decides where:

- When the browser calls a `js.FuncOf` handler, Go runs the handler and then every goroutine that can run, until each of them waits, and only then returns control to the browser. So a goroutine started with `go` in a click handler runs up to its first wait inside the click's own task.
- `Request`, `Open` and `Resume` call `getUserMedia` before their first wait, which is for the browser's answer. Started with `go` from a click handler, they ask for the camera within the click, as a JavaScript click handler would.
- A goroutine whose first wait needs the browser's event loop, such as `time.Sleep`, a timer, a `fetch`, or a channel that only a later event fills, gives control back to the browser there. Code after that wait runs in a later task, after the click handler has returned. Call `Request` or `Open` before such a wait, not after it.

```go
button.Call("addEventListener", "click", js.FuncOf(func(js.Value, []js.Value) any {
	go func() {
		cam, err := browser.Open(ctx, opts) // asks within the click
		// …
	}()
	return nil
}))
```

The Go side of this is checked: Go 1.27's runtime source returns to JavaScript only once every goroutine is waiting, and tests under Node show that a goroutine started from a handler has run before the handler returns while one that sleeps first has not, and that `go Request(…)` and `go Open(…)` have called `getUserMedia` by the time the handler returns. How long each browser keeps a click's activation is the browser's own; it has not been measured here.

`Request`, `Open` and `Resume` do not check user activation. The Media Capture and Streams specification does not make the camera request depend on it, and a browser with a stored grant shows no prompt at all, so refusing without activation would refuse calls that work. `browser.UserActivation()` reads `navigator.userActivation` for a program that wants to explain a refusal: an `ErrPermissionDenied` from a call made without activation may be the browser's policy rather than the user's answer, and a button for the user to press is the way to try again. The [camera page](../programs/#the-camera-page) logs it at each request and start.

## Options

```go
cam, err := browser.Open(ctx, browser.Options{
	Facing:    browser.FacingUser, // or FacingEnvironment, or leave unset
	Width:     1280,
	Height:    720,
	FrameRate: 30,
})
```

| Field | Meaning |
| --- | --- |
| `DeviceID` | Selects exactly one camera by the browser's ID. Empty leaves the choice to `Facing`, or to the browser. |
| `Facing` | Prefers a phone's front camera (`FacingUser`) or rear camera (`FacingEnvironment`). |
| `Width`, `Height` | Required. The size asked of the camera, and the bounds on returned frames. |
| `FrameRate` | A preferred capture rate. Zero leaves it to the browser. |
| `Aspect`, `Mirror` | Crop and flip the picture. See [Crop, mirror and GPU upload](../browser-picture/). |

`Facing`, `Width`, `Height` and `FrameRate` are preferences. The browser picks the nearest camera and mode it has, and `Settings` reports what it gave:

```go
s := cam.Settings()
// s.Width, s.Height, s.FrameRate, s.Facing, s.DeviceID, s.Label
```

A phone held upright delivers a portrait picture whatever was asked, and changes the size when it is rotated. Read `Settings` again when the size matters.

## Lifecycle

| Call | What it does |
| --- | --- |
| `browser.Request(ctx, opts)` | Asks for permission, then turns the camera off again at once. Use it to settle permission before the picture is needed. |
| `browser.Open(ctx, opts)` | Asks for the camera and waits for the first picture. |
| `cam.Pause()` | Turns the camera off. This stops the track, which also clears the browser's camera indicator. It also clears the package's own canvas, which held the last picture read. |
| `cam.Resume(ctx)` | Turns it on again with the same options and waits for the first picture. The browser may ask the user again. |
| `cam.Close()` | Turns the camera off for good, clears the package's canvas, and ends a waiting `Next`. |

`cam.Startup()` says how long the last `Open` or `Resume` took, from the call to the first picture. It includes time the user spent at a permission prompt.

The video element stays the same across a pause, so code that holds `cam.Video()` keeps working after `Resume`.

`Frame`, `FrameInto` and `Next` read pixels through a 2D canvas that the package creates and never attaches to the page. It holds the last picture read until the next one. A program cannot reach it, so `Pause`, `Close` and a failed `Resume` clear it, and so does any read that finds the stream lost (`Frame`, `FrameInto`, `Latest` or `Next` returning `ErrStreamLost`). Clearing sets its size to zero, which also gives back its memory; the next read sizes it again. The video element shows nothing once its stream is detached. Checked with the mock browser under Node.

If the context expires while the permission prompt is open, a grant that arrives later is stopped at once. The camera does not turn on behind a call that already gave up.

A browser that does not store the grant keeps it for the life of the page, so call `Request` and `Open` in the same page load.

## State

`cam.State()` reads the camera's state from the browser. Call it each frame or on a timer to drive a camera indicator.

| State | Meaning |
| --- | --- |
| `StateStarting` | `Resume` is waiting for the browser or the first picture. |
| `StateLive` | The camera is capturing. |
| `StateMuted` | Capture is interrupted, as when a phone sends the page to the background or another app takes the camera. The camera is still held, and it returns to live by itself. |
| `StatePaused` | `Pause` stopped the camera. It is off, and `Resume` can start it. |
| `StateLost` | Capture ended by itself: the user revoked access or the device went away. `Resume` asks for the camera again. |
| `StateEnded` | The camera was closed. |

When the browser pauses the video during an interruption, the package plays it again once frames can flow. It does this only for a camera you have open and have not paused.

## Failures

Every failure is a returned error. Test it with `errors.Is`.

| Error | When |
| --- | --- |
| `ErrPermissionDenied` | The user or the browser refused the camera. |
| `ErrNoCamera` | There is no camera, or none matches the options. Also matches `ErrDeviceUnavailable`. |
| `ErrCameraInUse` | The camera could not be read, usually because something else holds it. Also matches `ErrDeviceUnavailable`. |
| `ErrInsecureContext` | The page is neither HTTPS nor `localhost`. |
| `ErrUnsupported` | The browser has no camera API. |
| `ErrStreamLost` | The browser or the device ended capture. Also matches `io.EOF`. |

A request the browser refused is a `*browser.Error`, whose `Name` is the browser's own reason, such as `NotAllowedError`.

```go
cam, err := browser.Open(ctx, opts)
switch {
case errors.Is(err, browser.ErrPermissionDenied):
	// Tell the user how to allow the camera for this site.
case errors.Is(err, browser.ErrDeviceUnavailable):
	// No camera, or it is busy.
case err != nil:
	return err
}
```
