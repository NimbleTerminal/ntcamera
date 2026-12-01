---
title: "Crop, mirror and GPU upload"
weight: 40
---

# Crop, mirror and GPU upload

## Bounds follow the picture

`Width` and `Height` bound the frames `Frame` and `Next` return. The bounds follow the picture's orientation: the longer of the two bounds its longer side.

A phone held upright delivers a portrait picture whatever was asked. With bounds of 1280×720, its 720×1280 picture comes back whole, not shrunk to fit a landscape box. The picture is never enlarged.

## Crop to a shape

Set `Options.Aspect` to the shape you want, as width over height. The crop is the largest centered rectangle of that shape.

```go
browser.Options{
	Width:  1280,
	Height: 720,
	Aspect: 1, // a square from the middle of the picture
}
```

Zero keeps the camera's own shape.

## Mirror

`Options.Mirror` flips the picture left to right, as a mirror shows a face.

| Value | Effect |
| --- | --- |
| `MirrorAuto` (the default) | Mirrors a front camera and no other. |
| `MirrorOn` | Always mirrors. |
| `MirrorOff` | Never mirrors. |

Where the browser does not say which way the camera points, a camera asked for with `FacingUser` counts as a front camera.

`Frame` and `Next` apply the crop, the mirror and the scaling in a single canvas draw.

## Uploading to a GPU texture

A renderer with its own GPU texture can skip the copy into Go. Take the frame's description from `Latest`, hand the video element to the browser, and apply the crop and mirror when sampling.

```go
s, err := cam.Latest()
if err != nil {
	return err
}
if s.Seq != 0 && s.Seq != last {
	last = s.Seq
	// Upload s.Source whole. For WebGPU, in the page's script:
	//   queue.copyExternalImageToTexture(
	//       {source: video}, {texture}, [width, height])
	left, top, right, bottom := s.TexCoords()
	// Draw a quad whose corners use these texture coordinates.
}
```

`TexCoords` returns where the crop lies in a texture holding the whole picture: the left, top, right and bottom edges, each from 0 to 1. When the picture is mirrored, left and right are exchanged, so drawing with these coordinates flips it.

Two things to get right:

- **Upload the whole picture and crop when sampling.** Copying only the crop rectangle, by giving `copyExternalImageToTexture` an origin and a smaller size, killed the page in Safari 27.2 on an iPhone. The whole-picture upload ran there at 30 frames a second.
- **Upload in the same turn of the event loop as the `Latest` call.** The video element shows its newest frame at the moment of the upload, so a later upload may be a later frame than the one described.

`ntcamera/browser` does not touch the GPU. The upload is your renderer's call, and the [camera page](../programs/#the-camera-page) shows one in plain JavaScript.
