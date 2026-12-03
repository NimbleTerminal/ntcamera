package ntcamera

import "image"

// interfaceOrientation is a UIInterfaceOrientation raw value: which way the
// app's interface is turned.
type interfaceOrientation int

const (
	// interfacePending is an app's orientation before the main queue has
	// answered since the session started.
	interfacePending            interfaceOrientation = -1
	interfaceUnknown            interfaceOrientation = 0
	interfacePortrait           interfaceOrientation = 1
	interfacePortraitUpsideDown interfaceOrientation = 2
	// The bottom of the interface, where a home button would be, is on the
	// right.
	interfaceLandscapeRight interfaceOrientation = 3
	interfaceLandscapeLeft  interfaceOrientation = 4
)

// uprightTurns returns the clockwise quarter turns that make a built-in
// camera's buffer upright in the given interface orientation. A back
// camera's buffer is upright in landscape right and a front camera's in
// landscape left, because the front camera looks the other way. An unknown
// interface counts as portrait. An external or unknown camera does not turn
// with the screen and is left as it is.
func uprightTurns(position Position, orientation interfaceOrientation) int {
	if position != PositionFront && position != PositionBack {
		return 0
	}
	switch orientation {
	case interfaceLandscapeRight:
		if position == PositionFront {
			return 2
		}
		return 0
	case interfaceLandscapeLeft:
		if position == PositionFront {
			return 0
		}
		return 2
	case interfacePortraitUpsideDown:
		return 3
	}
	return 1
}

// frameTurns returns the quarter turns for a frame and whether to deliver
// it. An upright frame from a built-in camera waits for the interface
// orientation: while it is pending the frame is dropped, never turned with
// a guess. A camera that does not turn with the screen need not wait.
func frameTurns(upright bool, position Position, orientation interfaceOrientation) (int, bool) {
	if !upright {
		return 0, true
	}
	if orientation == interfacePending {
		return 0, position != PositionFront && position != PositionBack
	}
	return uprightTurns(position, orientation), true
}

// mirrorRGBA flips an image left to right in place.
func mirrorRGBA(img *image.RGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[img.PixOffset(b.Min.X, y):img.PixOffset(b.Max.X, y)]
		for i, j := 0, len(row)-4; i < j; i, j = i+4, j-4 {
			row[i], row[i+1], row[i+2], row[i+3], row[j], row[j+1], row[j+2], row[j+3] =
				row[j], row[j+1], row[j+2], row[j+3], row[i], row[i+1], row[i+2], row[i+3]
		}
	}
}
