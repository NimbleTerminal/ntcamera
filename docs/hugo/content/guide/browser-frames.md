---
title: "Taking frames in the browser"
weight: 30
---

# Taking frames in the browser

There are three ways to take a frame from an open camera. Pick one by what the program does with the picture.

| Call | Copies pixels into Go | Use it when |
| --- | --- | --- |
| `Frame` | Yes | A UI already has a tick, and wants the newest picture on each one. |
| `FrameInto` | Yes, into a picture you keep | As `Frame`, without a new picture for each frame. |
| `Next` | Yes | The program wants every frame, with the time it was captured. |
| `Latest` | No | A renderer uploads the video to a GPU texture itself. |

`Frame`, `FrameInto` and `Next` return pixels with the [crop and mirror](../browser-picture/) already applied.

## Frame: the newest picture, when you ask

`Frame` copies the newest camera frame into an image you own. It returns `nil, nil` when there is no frame newer than the last one it gave, and while the camera is paused.

```go
tick := time.NewTicker(time.Second / 30)
defer tick.Stop()
for {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tick.C:
		img, err := cam.Frame()
		if err != nil {
			return err
		}
		if img != nil {
			draw(img)
		}
	}
}
```

After `Close` it returns `io.EOF`. When the browser or the device ended capture it returns `ErrStreamLost`.

## FrameInto: the newest picture, into yours

`Frame` makes a new Go picture for every frame: 1.2 MB at 640×480. `FrameInto` copies into a picture you keep instead, and reports whether there was a new frame:

```go
var picture image.RGBA
for range tick.C {
	ok, err := cam.FrameInto(&picture)
	if err != nil {
		return err
	}
	if ok {
		draw(&picture)
	}
}
```

- It reuses the picture's memory only when the picture looks as `image.NewRGBA` makes one, with bounds that start at the origin and packed rows covering exactly them, and the frame is no larger than the picture. It never writes past `len(picture.Pix)`. Otherwise it gives the picture new memory and leaves the old memory alone: a `SubImage` cut from inside or at the bottom of its parent, whose memory belongs to the parent, or a slice whose capacity runs past its length, is never written outside its own pixels. Go cannot tell whether a slice's memory is shared, so a picture that passes the check and still shares it is written through: a full-width bottom band whose bounds start at the origin, cut from a picture whose bounds start above it, or a picture built by hand over shared memory. Either way it sets the picture's bounds to the frame's size, from the origin, and its stride to four bytes a pixel. When a phone turns, the picture turns with it and keeps its memory, since the frame's size in bytes is the same; a larger frame after a smaller one takes new memory.
- It returns `false, nil` and leaves the picture alone when there is no new frame and while the camera is paused. `Frame` and `FrameInto` share the count of frames read, so a frame either one returned is not returned again.
- A nil picture is an error, and the frame stays for the next call.
- The picture is yours between calls. Copy it, or finish with it, before the next call, which overwrites it.

Go then allocates nothing for a frame that fits. The browser still makes a new `ImageData` for every read, because a 2D canvas cannot read into an existing one. Checked with the mock browser under Node: the memory is reused, the size follows the picture, and the pixels match `Frame`'s. Not yet measured in a browser.

## Next: every frame, with its time

`Next` waits for the next frame and returns a `Sample`.

```go
for {
	s, err := cam.Next(ctx)
	if err != nil {
		return err
	}
	draw(s.Image)
	_ = s.Time    // when, on the page's performance.now() timeline
	_ = s.Dropped // frames the browser presented that this loop did not receive
}
```

`Sample.Kind` says what `Sample.Time` measures, because browsers differ in what they report:

| Kind | Meaning |
| --- | --- |
| `TimeCapture` | When the browser says the camera captured the frame. |
| `TimePresentation` | When the frame reached the compositor. Capture happened earlier by the browser's pipeline delay. |
| `TimeDelivery` | When `Next` read the frame. The browser offered no per-frame callback, so `Next` polled. |

A browser may pause or slow its frame callbacks for a hidden page. When they stop arriving, `Next` polls until they resume, and the frames missed meanwhile are added to `Dropped` at the next callback.

While the camera is paused, `Next` waits. `Close` ends a waiting call with `io.EOF`. Only one call may wait at a time.

## Latest: describe the frame, copy nothing

`Latest` describes the newest frame without reading its pixels. Call it from the render loop and act when `Seq` has changed.

```go
s, err := cam.Latest()
if err != nil {
	return err
}
if s.Seq != 0 && s.Seq != last {
	last = s.Seq
	upload(s.Source, s.Width, s.Height) // the video element, whole
}
```

`Seq` goes up by one for each camera frame. It is zero while the camera is paused or has no picture yet. `Source` is the video element, and `Width` and `Height` are the size of the camera picture.

`Latest` and `Next` describe a frame identically. `Crop` and `Mirrored` say which part of `Source` the picture is and whether to flip it, so a renderer that samples the video itself shows the same picture `Image` would hold. The next page shows how.

## What a Sample holds

| Field | From `Next` | From `Latest` |
| --- | --- | --- |
| `Image` | The pixels, cropped and mirrored | `nil` |
| `Time`, `Kind` | When, and what the time measures | The same, for the newest frame |
| `Dropped` | Frames missed so far | The same count |
| `Seq` | The frame's number | The frame's number |
| `Source` | The video element | The video element |
| `Width`, `Height` | Size of the camera picture | Size of the camera picture |
| `Crop`, `Mirrored` | What was applied to `Image` | What to apply when sampling `Source` |
