package ntcamera

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntcamera/internal/avfoundation"
	"nimbleterminal.dev/ntmediabox"
)

// bgraBuffer is a camera buffer whose pixel (x, y) holds B=x, G=y and
// R=tag, with pad bytes of junk after each row, and its layout as the
// bridge reports it.
func bgraBuffer(width, height, pad int, tag byte) ([]byte, avLayout) {
	stride := 4*width + pad
	buf := make([]byte, stride*height)
	for i := range buf {
		buf[i] = 0xEE
	}
	for y := range height {
		for x := range width {
			i := y*stride + 4*x
			buf[i], buf[i+1], buf[i+2], buf[i+3] = byte(x), byte(y), tag, 0
		}
	}
	return buf, avLayout{format: fourCCBGRA, width: width, height: height, stride: stride, size: len(buf)}
}

// reader maps a test buffer as the cgo backend maps AVFoundation's: a
// request past the buffer is a read out of bounds and fails the test.
type reader struct {
	t     *testing.T
	buf   []byte
	calls int
}

func (r *reader) read(n int) []byte {
	r.t.Helper()
	r.calls++
	if n < 0 || n > len(r.buf) {
		r.t.Fatalf("read %d bytes of a %d-byte buffer", n, len(r.buf))
	}
	return r.buf[:n:n]
}

// sourceOf returns the source pixel an output RGBA pixel came from, after
// checking it came from a buffer tagged tag.
func sourceOf(t *testing.T, pix []byte, w, x, y int, tag byte) (int, int) {
	t.Helper()
	i := 4 * (y*w + x)
	if pix[i] != tag || pix[i+3] != 255 {
		t.Fatalf("output (%d,%d) holds %v, not a pixel of buffer %d", x, y, pix[i:i+4], tag)
	}
	return int(pix[i+2]), int(pix[i+1])
}

// checkPicture checks that every output pixel came from the source pixel
// from says, in a buffer tagged tag.
func checkPicture(t *testing.T, pix []byte, w, h int, tag byte, from func(x, y int) (int, int)) {
	t.Helper()
	if len(pix) != 4*w*h {
		t.Fatalf("%d bytes for %dx%d", len(pix), w, h)
	}
	for y := range h {
		for x := range w {
			sx, sy := sourceOf(t, pix, w, x, y, tag)
			if wx, wy := from(x, y); sx != wx || sy != wy {
				t.Fatalf("output (%d,%d) came from (%d,%d), want (%d,%d)", x, y, sx, sy, wx, wy)
			}
		}
	}
}

func same(x, y int) (int, int) { return x, y }

// A camera may hand back a buffer of another size than the one asked for:
// with its sides swapped, another aspect ratio, smaller or larger. Each is
// read at its own size and stride.
func TestAVFramesReadTheDeliveredSize(t *testing.T) {
	for _, c := range []struct {
		name          string
		width, height int
		pad           int
	}{
		{"as asked", 16, 9, 0},
		{"sides swapped", 9, 16, 0},
		{"four by three", 12, 9, 8},
		{"square", 9, 9, 4},
		{"smaller", 8, 4, 0},
		{"larger", 32, 18, 64},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &avFrames{width: 16, height: 9}
			buf, l := bgraBuffer(c.width, c.height, c.pad, 1)
			r := &reader{t: t, buf: buf}
			pix, w, h, err := f.frame(l, r.read, 64, 64)
			if err != nil {
				t.Fatal(err)
			}
			if w != c.width || h != c.height {
				t.Fatalf("frame %dx%d from a %dx%d buffer", w, h, c.width, c.height)
			}
			checkPicture(t, pix, w, h, 1, same)
		})
	}
}

// A front camera's buffer with its sides swapped, in a portrait interface,
// is turned a quarter turn as any front camera buffer is, and fits the box
// at its turned size.
func TestAVFramesTurnADeliveredSize(t *testing.T) {
	f := &avFrames{width: 16, height: 9, upright: true, position: PositionFront}
	buf, l := bgraBuffer(9, 16, 12, 2)
	r := &reader{t: t, buf: buf}
	pix, w, h, err := f.frame(l, r.read, 64, 64)
	if err != nil {
		t.Fatal(err)
	}
	if w != 16 || h != 9 {
		t.Fatalf("a 9x16 buffer turned a quarter turn gave %dx%d", w, h)
	}
	checkPicture(t, pix, w, h, 2, func(x, y int) (int, int) { return y, 16 - 1 - x })
	// Into a box smaller than the buffer, the turned picture shrinks to fit.
	if _, w, h, err = f.frame(l, r.read, 8, 8); err != nil || w != 8 || h != 4 {
		t.Fatalf("into an 8x8 box: %dx%d, %v", w, h, err)
	}
}

// The size can change from one buffer to the next, as when a camera
// changes its format: each is read at its own size, with the same memory
// when it fits.
func TestAVFramesFollowASizeThatChanges(t *testing.T) {
	f := &avFrames{width: 16, height: 9}
	for i, size := range []image.Point{{16, 9}, {9, 16}, {4, 3}, {32, 18}, {1, 1}, {16, 9}} {
		tag := byte(10 + i)
		buf, l := bgraBuffer(size.X, size.Y, 4*i, tag)
		r := &reader{t: t, buf: buf}
		pix, w, h, err := f.frame(l, r.read, 64, 64)
		if err != nil {
			t.Fatalf("buffer %d, %v: %v", i, size, err)
		}
		if w != size.X || h != size.Y {
			t.Fatalf("buffer %d: frame %dx%d from %v", i, w, h, size)
		}
		checkPicture(t, pix, w, h, tag, same)
	}
}

// A connection that turned the buffer itself is turned back, so the frame
// is the same as from an unturned buffer.
func TestAVFramesUndoAConnectionsTurn(t *testing.T) {
	// The sensor's 16x9 picture, turned clockwise a quarter turn by the
	// connection, arrives as 9x16 whose pixel (x, y) is the sensor's
	// (y, 8-x). The pattern stands for the sensor's coordinates.
	for _, c := range []struct {
		rotation int
		upright  bool
	}{{90, false}, {-270, false}, {450, false}, {90, true}} {
		f := &avFrames{width: 16, height: 9, upright: c.upright, position: PositionBack}
		stride := 9 * 4
		buf := make([]byte, stride*16)
		for y := range 16 {
			for x := range 9 {
				i := y*stride + 4*x
				buf[i], buf[i+1], buf[i+2] = byte(y), byte(9-1-x), 3
			}
		}
		l := avLayout{format: fourCCBGRA, width: 9, height: 16, stride: stride, size: len(buf), rotation: c.rotation}
		r := &reader{t: t, buf: buf}
		pix, w, h, err := f.frame(l, r.read, 64, 64)
		if err != nil {
			t.Fatalf("rotation %d: %v", c.rotation, err)
		}
		if c.upright {
			// A back camera in portrait takes one quarter turn from the
			// sensor's picture, which the connection already gave.
			if w != 9 || h != 16 {
				t.Fatalf("rotation %d, upright: %dx%d", c.rotation, w, h)
			}
			checkPicture(t, pix, w, h, 3, func(x, y int) (int, int) { return y, 9 - 1 - x })
			continue
		}
		if w != 16 || h != 9 {
			t.Fatalf("rotation %d: %dx%d, want the sensor's 16x9", c.rotation, w, h)
		}
		checkPicture(t, pix, w, h, 3, same)
	}
}

// avFrameError runs one buffer whose layout is wrong and returns the error,
// checking that nothing was read and nothing panicked.
func avFrameError(t *testing.T, l avLayout, buf []byte) error {
	t.Helper()
	f := &avFrames{width: 16, height: 9}
	r := &reader{t: t, buf: buf}
	var err error
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("%+v: panicked: %v", l, p)
			}
		}()
		var pix []byte
		pix, _, _, err = f.frame(l, r.read, 64, 64)
		if err == nil {
			t.Fatalf("%+v: accepted, giving %d bytes", l, len(pix))
		}
	}()
	if r.calls != 0 {
		t.Fatalf("%+v: read the buffer before rejecting it", l)
	}
	return err
}

// Each kind of unreadable buffer has its own error, which says what was
// asked for and what came, in numbers only.
func TestAVFramesNameWhatIsWrong(t *testing.T) {
	buf, good := bgraBuffer(16, 9, 0, 4)
	huge := int(^uint(0) >> 1)
	with := func(change func(*avLayout)) avLayout {
		l := good
		change(&l)
		return l
	}
	for _, c := range []struct {
		name   string
		layout avLayout
		want   []string
	}{
		{"another pixel format", with(func(l *avLayout) { l.format = 0x34323066 }),
			[]string{"pixel format '420f', not 'BGRA'", "asked for 16x9, delivered 16x9"}},
		{"an unprintable pixel format", with(func(l *avLayout) { l.format = 0x20 }),
			[]string{"pixel format 0x00000020, not 'BGRA'", "asked for 16x9, delivered 16x9"}},
		{"the lock failed", with(func(l *avLayout) { l.lock = -6660 }),
			[]string{"could not lock", "CVReturn -6660", "asked for 16x9, delivered 16x9, pixel format 'BGRA'"}},
		{"no width", with(func(l *avLayout) { l.width = 0 }),
			[]string{"unusable buffer size", "asked for 16x9, delivered 0x9, pixel format 'BGRA'"}},
		{"negative height", with(func(l *avLayout) { l.height = -9 }),
			[]string{"unusable buffer size", "delivered 16x-9"}},
		{"absurd width", with(func(l *avLayout) { l.width = 1 << 40 }),
			[]string{"unusable buffer size", fmt.Sprintf("delivered %dx9", 1<<40)}},
		{"absurd height", with(func(l *avLayout) { l.height = huge }),
			[]string{"unusable buffer size", fmt.Sprintf("delivered 16x%d", huge)}},
		{"stride below the width", with(func(l *avLayout) { l.stride = 63 }),
			[]string{"unusable row stride", "63 bytes a row", "asked for 16x9, delivered 16x9"}},
		{"negative stride", with(func(l *avLayout) { l.stride = -64 }),
			[]string{"unusable row stride", "-64 bytes a row"}},
		{"stride that overflows the buffer", with(func(l *avLayout) { l.stride = huge / 4 }),
			[]string{"unusable row stride"}},
		{"buffer short of its rows", with(func(l *avLayout) { l.size = len(buf) - 1 }),
			[]string{"unusable row stride", fmt.Sprintf("%d bytes in all", len(buf)-1)}},
		{"negative size", with(func(l *avLayout) { l.size = -1 }),
			[]string{"unusable row stride", "-1 bytes in all"}},
		{"too large to be a camera's", avLayout{format: fourCCBGRA, width: 16384, height: 16384, stride: 16384 * 4, size: 16384 * 16384 * 4},
			[]string{"unusable row stride", "delivered 16384x16384"}},
		{"no address", with(func(l *avLayout) { l.unmapped = true }),
			[]string{"gave no address", "asked for 16x9, delivered 16x9, pixel format 'BGRA'"}},
		{"turned by an odd angle", with(func(l *avLayout) { l.rotation = 45 }),
			[]string{"turned the camera buffer by 45 degrees", "asked for 16x9, delivered 16x9"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := avFrameError(t, c.layout, buf)
			msg := err.Error()
			if !strings.HasPrefix(msg, "ntcamera: AVFoundation ") {
				t.Errorf("%q does not say where it comes from", msg)
			}
			for _, want := range c.want {
				if !strings.Contains(msg, want) {
					t.Errorf("%q does not say %q", msg, want)
				}
			}
		})
	}
	// The kinds are told apart by their text.
	kinds := map[string]bool{}
	for _, l := range []avLayout{
		with(func(l *avLayout) { l.format = 0x34323066 }),
		with(func(l *avLayout) { l.lock = -6660 }),
		with(func(l *avLayout) { l.width = 0 }),
		with(func(l *avLayout) { l.stride = 1 }),
		with(func(l *avLayout) { l.unmapped = true }),
	} {
		msg := avFrameError(t, l, buf).Error()
		kind, _, ok := strings.Cut(msg, "(")
		if !ok {
			t.Fatalf("%q gives no numbers", msg)
		}
		kinds[kind] = true
	}
	if len(kinds) != 5 {
		t.Fatalf("five kinds of fault share text: %v", kinds)
	}
}

// avScript is a stand-in for the AVFoundation backend: each frame hands
// over the next buffer of its script through the backend's own avFrames,
// and the last one again once the script is done. With holdLast, it has no
// buffer in place of the last one until the test calls releaseLast, so
// what that buffer does cannot overtake the frames before it.
type avScript struct {
	frames   avFrames
	buffers  [][]byte
	layouts  []avLayout
	next     int
	running  bool
	holdLast bool
	released atomic.Bool
}

func (c *avScript) releaseLast() { c.released.Store(true) }

func (c *avScript) Start(format string, width, height int) error {
	c.frames.width, c.frames.height = width, height
	c.running = true
	return nil
}

func (c *avScript) Release() error {
	c.running = false
	c.frames.sampler = avfoundation.Sampler{}
	return nil
}

func (c *avScript) Frame(boxW, boxH int) ([]byte, int, int, error) {
	if !c.running {
		return nil, 0, 0, errors.New("Frame called while stopped")
	}
	i := min(c.next, len(c.layouts)-1)
	if c.holdLast && i == len(c.layouts)-1 && !c.released.Load() {
		return nil, 0, 0, nil
	}
	c.next++
	buf := c.buffers[i]
	return c.frames.frame(c.layouts[i], func(n int) []byte { return buf[:n:n] }, boxW, boxH)
}

func (c *avScript) add(buf []byte, l avLayout) {
	c.buffers = append(c.buffers, buf)
	c.layouts = append(c.layouts, l)
}

// The first buffers after a start may come at another size, or swap their
// sides, before the size asked for: the session plays on and delivers each.
// A buffer in a pixel format ntcamera cannot read fails it, saying why. The
// unreadable buffer is held back until every frame before it has arrived,
// so a slow test cannot see the failure first.
func TestAVSizeChangesKeepTheSessionPlaying(t *testing.T) {
	cam := &avScript{holdLast: true}
	for i, size := range []image.Point{{20, 15}, {9, 16}, {16, 9}, {16, 9}} {
		buf, l := bgraBuffer(size.X, size.Y, 8, byte(20+i))
		cam.add(buf, l)
	}
	buf, l := bgraBuffer(16, 9, 0, 30)
	l.format = 0x34323076 // '420v'
	cam.add(buf, l)
	frames := make(chan ntmediabox.Frame, 64)
	session, statuses := pipeSessionWith(t, cam, Mode{"camera", "BGRA", 16, 9}, SessionOptions{Output: image.Pt(64, 64)}, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	want := []image.Point{{20, 15}, {9, 16}, {16, 9}, {16, 9}}
	for i, size := range want {
		var f ntmediabox.Frame
	wait:
		for {
			select {
			case f = <-frames:
				break wait
			case s := <-statuses:
				if s.State == ntmediabox.Failed {
					t.Fatalf("failed before frame %d: %s", i, s.Err)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("no frame %d", i)
			}
		}
		if got := f.Image.Bounds().Size(); got != size {
			t.Fatalf("frame %d: %v, want %v", i, got, size)
		}
		if tag := f.Image.Pix[0]; tag != byte(20+i) {
			t.Fatalf("frame %d came from buffer %d", i, tag-20)
		}
	}
	cam.releaseLast()
	for {
		s := receive(t, statuses)
		if s.State == ntmediabox.Failed {
			if !strings.Contains(s.Err, "'420v'") {
				t.Fatalf("failure %q does not name the pixel format", s.Err)
			}
			break
		}
	}
	if session.State() != ntmediabox.Failed {
		t.Fatalf("state %v", session.State())
	}
}

// Whatever numbers the bridge reports for a buffer of the size it says,
// including the interface orientation and the coordinator's angles, and
// whether it handed the buffer back with an address, a frame never panics
// and reads nothing past the buffer. A rejected or dropped buffer is not
// read at all, a buffer whose lock failed or that has no address is
// rejected, and an accepted one gives a picture that fits the box.
func FuzzAVFrame(f *testing.F) {
	none := avAngleNone
	f.Add(1, int(fourCCBGRA), 16, 9, 64, 576, 0, 0, true, true, 64, 64, false, uint8(1), none, none)
	f.Add(1, int(fourCCBGRA), 9, 16, 40, 640, 90, 0, true, true, 8, 8, true, uint8(3), 90, none)
	f.Add(1, 0x34323066, 16, 9, 64, 576, 0, 0, true, true, 64, 64, false, uint8(0), none, none)
	f.Add(1, int(fourCCBGRA), 1<<20, 1, 1<<22, 1<<20, 0, 0, true, true, 4096, 4096, true, uint8(2), 0, 0)
	f.Add(1, int(fourCCBGRA), 3, 5, -12, 60, -270, 0, true, true, 1, 1, true, uint8(4), 270, 180)
	f.Add(1, int(fourCCBGRA), 16, 9, 64, 576, 0, -6660, false, false, 64, 64, false, uint8(1), none, none)
	f.Add(1, int(fourCCBGRA), 16, 9, 64, 576, 0, 0, true, false, 64, 64, false, uint8(1), none, none)
	f.Add(1, int(fourCCBGRA), 16, 9, 64, 576, avRotationNotFinite, 0, true, true, 64, 64, false, uint8(1), avRotationNotFinite, avRotationNotFinite)
	f.Add(1, int(fourCCBGRA), 9, 16, 36, 576, 0, 0, true, true, 64, 64, true, uint8(2), 0, 45)
	f.Add(0, 0, 0, 0, 0, 0, 0, 0, false, false, 64, 64, false, uint8(1), none, none)
	f.Fuzz(func(t *testing.T, taken, format, width, height, stride, size, rotation, lock int, handed, mapped bool, boxW, boxH int, upright bool, orientation uint8, horizon, relative int) {
		// The bridge reports CoreVideo's data size, which the buffer holds.
		// ntmediabox gives a box of 1 to 4096 a side.
		if size > 1<<20 || boxW < 1 || boxH < 1 || boxW > ntmediabox.MaxFrameSide || boxH > ntmediabox.MaxFrameSide {
			t.Skip()
		}
		var raw [avLayoutSlots]int
		raw[avSlotTaken], raw[avSlotFormat], raw[avSlotWidth], raw[avSlotHeight] = taken, format, width, height
		raw[avSlotStride], raw[avSlotSize], raw[avSlotRotation], raw[avSlotLock] = stride, size, rotation, lock
		raw[avSlotInterface], raw[avSlotHorizonAngle], raw[avSlotInterfaceAngle] = int(orientation%6)-1, horizon, relative
		l, ok := avLayoutOf(raw, handed, mapped)
		if !ok {
			return
		}
		position := Position(orientation / 6 % 4)
		probe := &avFrames{upright: upright, position: position}
		if turns, _, _ := probe.quarterTurns(l); turns < 0 || turns > 3 {
			t.Fatalf("%+v: %d quarter turns", l, turns)
		}
		buf := make([]byte, max(size, 0))
		fr := &avFrames{width: 1280, height: 720, upright: upright, position: position}
		r := &reader{t: t, buf: buf}
		pix, w, h, err := fr.frame(l, r.read, boxW, boxH)
		switch {
		case (l.lock != 0 || l.unmapped) && err == nil:
			t.Fatalf("%+v: accepted a buffer that is not locked or has no address", l)
		case err != nil && r.calls != 0:
			t.Fatalf("%+v: read a buffer it then rejected: %v", l, err)
		case err == nil && pix == nil && r.calls != 0:
			t.Fatalf("%+v: read a buffer it dropped", l)
		case err == nil && pix != nil && (w < 1 || h < 1 || w > boxW || h > boxH || len(pix) != 4*w*h):
			t.Fatalf("%+v into %dx%d: %dx%d with %d bytes", l, boxW, boxH, w, h, len(pix))
		}
	})
}

// The bridge's numbers become a layout as the cgo backend reads them: no
// buffer at all, a buffer handed back and mapped, a buffer kept back with
// or without its lock's CVReturn, one handed back without an address, and
// one handed back though the numbers say there was none.
func TestAVLayoutOfTheBridgesNumbers(t *testing.T) {
	numbers := func(taken, format, width, height, stride, size, rotation, lock int) [avLayoutSlots]int {
		var raw [avLayoutSlots]int
		raw[avSlotTaken], raw[avSlotFormat], raw[avSlotWidth], raw[avSlotHeight] = taken, format, width, height
		raw[avSlotStride], raw[avSlotSize], raw[avSlotRotation], raw[avSlotLock] = stride, size, rotation, lock
		raw[avSlotHorizonAngle], raw[avSlotInterfaceAngle] = avAngleNone, avAngleNone
		return raw
	}
	if l, ok := avLayoutOf([avLayoutSlots]int{}, false, false); ok {
		t.Fatalf("no buffer read as %+v", l)
	}
	l, ok := avLayoutOf(numbers(1, fourCCBGRA, 16, 9, 64, 576, 90, 0), true, true)
	if want := (avLayout{format: fourCCBGRA, width: 16, height: 9, stride: 64, size: 576, rotation: 90}); !ok || l != want {
		t.Fatalf("a mapped buffer read as %+v, %v; want %+v", l, ok, want)
	}
	for _, c := range []struct {
		name           string
		raw            [avLayoutSlots]int
		handed, mapped bool
		want           string
	}{
		{"lock failed", numbers(1, fourCCBGRA, 16, 9, 64, 576, 0, -6660), false, false, "CVReturn -6660"},
		{"kept back without a reason", numbers(1, fourCCBGRA, 16, 9, 64, 576, 0, 0), false, false, "CVReturn -1"},
		{"no address", numbers(1, fourCCBGRA, 16, 9, 64, 576, 0, 0), true, false, "gave no address"},
		{"handed back with no numbers", [avLayoutSlots]int{}, true, true, "pixel format 0x00000000"},
		{"an angle that is no number", numbers(1, fourCCBGRA, 16, 9, 64, 576, avRotationNotFinite, 0), true, true, "an angle that is not a finite number"},
	} {
		l, ok := avLayoutOf(c.raw, c.handed, c.mapped)
		if !ok {
			t.Errorf("%s: read as no buffer", c.name)
			continue
		}
		buf := make([]byte, 576)
		if err := avFrameError(t, l, buf); !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %q does not say %q", c.name, err, c.want)
		}
	}
}

// Capture.swift names the layout's places in the order Go reads them, and
// the same stand-ins for an angle that is not a finite number and for one
// not read.
func TestAVLayoutSlotsMatchTheBridge(t *testing.T) {
	src, err := os.ReadFile("internal/avfoundation/Capture.swift")
	if err != nil {
		t.Fatal(err)
	}
	cases := regexp.MustCompile(`enum LayoutSlot: Int, CaseIterable \{\s*case ([A-Za-z, ]+)\n`).FindSubmatch(src)
	if cases == nil {
		t.Fatal("Capture.swift has no LayoutSlot cases")
	}
	got := strings.Split(string(cases[1]), ", ")
	want := []string{"taken", "format", "width", "height", "stride", "size", "rotation", "lock", "interface", "horizonAngle", "interfaceAngle"}
	if len(want) != avLayoutSlots || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Capture.swift's slots %v, Go's %d in the order %v", got, avLayoutSlots, want)
	}
	if !strings.Contains(string(src), "private let rotationNotFinite = Int(Int32.min)") || avRotationNotFinite != math.MinInt32 {
		t.Fatal("Capture.swift and Go disagree on the stand-in for an angle that is not a finite number")
	}
	if !strings.Contains(string(src), "private let angleNone = Int(Int32.min) + 1") || avAngleNone != math.MinInt32+1 {
		t.Fatal("Capture.swift and Go disagree on the stand-in for an angle not read")
	}
}
