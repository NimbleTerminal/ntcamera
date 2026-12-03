package ntcamera

import (
	"image"
	"testing"

	"nimbleterminal.dev/ntmediabox"
)

// The clockwise quarter turns that make a sensor buffer upright, following
// Apple's EXIF orientations for back (.right, .up, .down, .left) and front
// (.leftMirrored, .downMirrored, .upMirrored, .rightMirrored, less the
// mirror) cameras in portrait, landscape right, landscape left and upside
// down.
func TestUprightTurns(t *testing.T) {
	cases := []struct {
		position    Position
		orientation interfaceOrientation
		turns       int
	}{
		{PositionBack, interfacePortrait, 1},
		{PositionBack, interfaceLandscapeRight, 0},
		{PositionBack, interfaceLandscapeLeft, 2},
		{PositionBack, interfacePortraitUpsideDown, 3},
		{PositionFront, interfacePortrait, 1},
		{PositionFront, interfaceLandscapeRight, 2},
		{PositionFront, interfaceLandscapeLeft, 0},
		{PositionFront, interfacePortraitUpsideDown, 3},
		// An unknown interface is taken as portrait.
		{PositionBack, interfaceUnknown, 1},
		{PositionFront, interfaceOrientation(9), 1},
		// A camera that does not turn with the screen is left as it is.
		{PositionExternal, interfacePortrait, 0},
		{PositionExternal, interfaceLandscapeLeft, 0},
		{PositionUnknown, interfacePortrait, 0},
	}
	for _, c := range cases {
		if got := uprightTurns(c.position, c.orientation); got != c.turns {
			t.Errorf("%v camera, interface %d: %d turns, want %d", c.position, c.orientation, got, c.turns)
		}
	}
}

func TestSessionOptionsOutput(t *testing.T) {
	mode := Mode{"default", "BGRA", 1920, 1080}
	for _, c := range []struct {
		opts SessionOptions
		want image.Point
	}{
		{SessionOptions{}, image.Pt(1920, 1080)},
		{SessionOptions{Output: image.Pt(640, 360)}, image.Pt(640, 360)},
		// Upright frames turn, so the default box holds either shape whole.
		{SessionOptions{Upright: true}, image.Pt(1920, 1920)},
		{SessionOptions{Upright: true, Output: image.Pt(640, 360)}, image.Pt(640, 360)},
	} {
		if got := c.opts.output(mode); got != c.want {
			t.Errorf("%+v: output %v, want %v", c.opts, got, c.want)
		}
	}
}

func TestMirrorRGBA(t *testing.T) {
	for _, width := range []int{1, 3, 4} {
		img := image.NewRGBA(image.Rect(0, 0, width, 2))
		for i := range img.Pix {
			img.Pix[i] = byte(i)
		}
		mirrorRGBA(img)
		for y := range 2 {
			for x := range width {
				i, j := img.PixOffset(x, y), 4*(y*width+width-1-x)
				if got, want := img.Pix[i:i+4], []byte{byte(j), byte(j + 1), byte(j + 2), byte(j + 3)}; string(got) != string(want) {
					t.Fatalf("width %d: pixel (%d,%d) = %v, want %v", width, x, y, got, want)
				}
			}
		}
	}
}

// patternCapture delivers frames whose pixel (x, y) is red x, green y.
type patternCapture struct{ testCapture }

func (c *patternCapture) Frame(w, h int) ([]byte, int, int, error) {
	pix, _, _, _ := c.testCapture.Frame(w, h)
	for y := range h {
		for x := range w {
			i := 4 * (y*w + x)
			pix[i], pix[i+1], pix[i+3] = byte(x), byte(y), 255
		}
	}
	return pix, w, h, nil
}

func TestMirroredSessionFrames(t *testing.T) {
	for _, mirror := range []bool{false, true} {
		frames := make(chan ntmediabox.Frame, 4)
		session, statuses := pipeSessionWith(t, new(patternCapture), Mode{"video0", "YUYV", 640, 480}, SessionOptions{Mirror: mirror}, func(f ntmediabox.Frame) {
			select {
			case frames <- f:
			default:
			}
		})
		waitFor(t, statuses, ntmediabox.Playing)
		f := receive(t, frames)
		if f.Gen != session.Gen() || f.Image.Bounds().Size() != image.Pt(4, 3) {
			t.Fatalf("unexpected frame %+v", f)
		}
		left := f.Image.RGBAAt(0, 1)
		if want := map[bool]uint8{false: 0, true: 3}[mirror]; left.R != want || left.G != 1 {
			t.Fatalf("mirror %v: left pixel %+v, want red %d", mirror, left, want)
		}
	}
}

// Inside an app the interface orientation is pending until the main queue
// has answered once after the session starts. An upright frame from a
// built-in camera is dropped until then, never turned with a guess.
func TestFrameTurns(t *testing.T) {
	cases := []struct {
		upright     bool
		position    Position
		orientation interfaceOrientation
		turns       int
		deliver     bool
	}{
		{false, PositionBack, interfacePending, 0, true},
		{false, PositionFront, interfaceLandscapeRight, 0, true},
		{true, PositionBack, interfacePending, 0, false},
		{true, PositionFront, interfacePending, 0, false},
		{true, PositionExternal, interfacePending, 0, true},
		{true, PositionUnknown, interfacePending, 0, true},
		{true, PositionBack, interfaceLandscapeLeft, 2, true},
		{true, PositionFront, interfaceLandscapeRight, 2, true},
		// Outside an app, or with no window scene, portrait is assumed.
		{true, PositionBack, interfaceUnknown, 1, true},
	}
	for _, c := range cases {
		turns, deliver := frameTurns(c.upright, c.position, c.orientation)
		if turns != c.turns || deliver != c.deliver {
			t.Errorf("upright %v, %v camera, interface %d: %d turns, deliver %v; want %d, %v",
				c.upright, c.position, c.orientation, turns, deliver, c.turns, c.deliver)
		}
	}
}
