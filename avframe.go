package ntcamera

import (
	"fmt"

	"nimbleterminal.dev/ntcamera/internal/avfoundation"
)

// fourCCBGRA is kCVPixelFormatType_32BGRA, the pixel format the bridge asks
// AVFoundation for and the only one it reads.
const fourCCBGRA = 0x42475241

// The largest buffer the bridge reads: no side over maxAVBufferSide pixels
// and no more than maxAVBufferBytes in all. A camera's largest video buffer
// is a fraction of either, so a buffer over them is a fault, not a picture.
const (
	maxAVBufferSide  = 16384
	maxAVBufferBytes = 256 << 20
)

// The numbers ntcam_take_frame reports about a buffer, by their place in
// its layout array, and how many there are. Capture.swift's LayoutSlot
// names the same places in the same order.
const (
	avSlotTaken    = iota // 1 if there was a buffer, else 0
	avSlotFormat          // CoreVideo pixel format
	avSlotWidth           // pixels
	avSlotHeight          // pixels
	avSlotStride          // bytes per row
	avSlotSize            // bytes in the buffer
	avSlotRotation        // degrees the connection turned it, clockwise
	avSlotLock            // CVReturn of the read lock
	// For an upright frame, what the bridge last read on the main queue:
	// the interface orientation, a UIInterfaceOrientation raw value or -1
	// while pending, and the rotation coordinator's angles for the camera,
	// in degrees or a stand-in.
	avSlotInterface      // interface orientation
	avSlotHorizonAngle   // horizon-level capture angle (iOS 17 and later)
	avSlotInterfaceAngle // angle relative to the interface orientation (iOS 27 and later)
	avLayoutSlots
)

// avRotationNotFinite is the rotation or angle the bridge reports for one
// that is not a finite number, and avAngleNone the angle it reports where it
// read none: before iOS 17 or 27, outside an app, or for a frame that is not
// upright. Capture.swift's rotationNotFinite and angleNone are the same.
const (
	avRotationNotFinite = -1 << 31
	avAngleNone         = avRotationNotFinite + 1
)

// avAngle is a rotation coordinator angle the bridge read, in degrees
// clockwise, which may be avRotationNotFinite. The zero value is an angle
// not read.
type avAngle struct {
	degrees int
	read    bool
}

// quarter returns the clockwise quarter turns an angle stands for, and
// whether it stands for any: an angle read, a finite number of no more than
// ten full turns either way, and within ten degrees of a quarter turn. Its
// arithmetic cannot overflow.
func (a avAngle) quarter() (int, bool) {
	if !a.read || a.degrees < -3600 || a.degrees > 3600 {
		return 0, false
	}
	d := a.degrees % 360
	if d < 0 {
		d += 360
	}
	nearest := (d + 45) / 90 // 0 to 4
	if off := d - 90*nearest; off < -10 || off > 10 {
		return 0, false
	}
	return nearest % 4, true
}

func avAngleOf(raw int) avAngle {
	if raw == avAngleNone {
		return avAngle{}
	}
	return avAngle{degrees: raw, read: true}
}

// avLayoutOf reads what ntcam_take_frame reported: its numbers, whether it
// handed a buffer back, and whether that buffer came with a base address.
// ok is false when there was no buffer. A buffer kept back is one whose
// lock failed, with its CVReturn, or -1 when the bridge gave none.
func avLayoutOf(raw [avLayoutSlots]int, handed, mapped bool) (l avLayout, ok bool) {
	if raw[avSlotTaken] == 0 && !handed {
		return avLayout{}, false
	}
	l = avLayout{
		format: uint32(raw[avSlotFormat]), width: raw[avSlotWidth], height: raw[avSlotHeight],
		stride: raw[avSlotStride], size: raw[avSlotSize], rotation: raw[avSlotRotation], lock: raw[avSlotLock],
		orientation: interfaceOrientation(raw[avSlotInterface]),
		horizon:     avAngleOf(raw[avSlotHorizonAngle]), relative: avAngleOf(raw[avSlotInterfaceAngle]),
	}
	if !handed && l.lock == 0 {
		l.lock = -1
	}
	l.unmapped = handed && !mapped
	return l, true
}

// avLayout is what the AVFoundation bridge says about a buffer it hands
// over. Every field is a number AVFoundation reports; none is a pixel.
type avLayout struct {
	format        uint32 // CoreVideo pixel format, a four-character code
	width, height int
	stride        int  // bytes from one row to the next
	size          int  // bytes in the buffer
	rotation      int  // degrees the video connection turned it clockwise
	lock          int  // CVReturn of the read lock: 0 when it is locked
	unmapped      bool // locked, but with no base address

	// For an upright frame: the interface orientation, and the rotation
	// coordinator's angle relative to the interface orientation for the
	// camera, which sets the turn, and its horizon-level capture angle,
	// which is read only to be reported. None is about the buffer's memory.
	orientation       interfaceOrientation
	horizon, relative avAngle
}

// avFrames turns the buffers the AVFoundation bridge hands over into
// frames. The cgo backend feeds it; tests feed it buffers of their own.
type avFrames struct {
	// width and height are the size asked for. A buffer may come at
	// another size; they serve only to say so when one cannot be read.
	width, height int
	// upright turns each frame for the interface orientation of the
	// moment it is sampled. position is the started camera's.
	upright  bool
	position Position
	// sampler keeps the converted frame's memory for the next frame:
	// Serve has sent a frame before it asks for another.
	sampler avfoundation.Sampler
	// info is the numbers behind the last frame delivered, once informed;
	// infoFormat is the pixel format its PixelFormat was written for.
	info       CaptureInfo
	infoFormat uint32
	informed   bool
}

// turnSource says where an upright frame's turn came from.
type turnSource int

const (
	turnNone           turnSource = iota // not turned for the interface
	turnInterfaceAngle                   // the coordinator's angle for the interface orientation
	turnTable                            // the turn table
)

// quarterTurns returns the clockwise quarter turns that make the sensor's
// own buffer upright for the frame's interface orientation, where they came
// from, and whether to deliver the frame at all: the rotation
// coordinator's angle for the interface orientation where there is a usable
// one (iOS 27 and later), which knows how the camera is mounted and does
// not follow gravity; otherwise the turn table, as on every version before.
// The coordinator's horizon-level angle follows gravity, not the interface,
// and never sets the turn. A frame that is not upright, or from a camera
// that does not turn with the screen, is not turned; an upright frame from
// a built-in camera waits for the interface orientation (frameTurns).
func (f *avFrames) quarterTurns(l avLayout) (int, turnSource, bool) {
	table, deliver := frameTurns(f.upright, f.position, l.orientation)
	if !deliver || !f.upright || (f.position != PositionFront && f.position != PositionBack) {
		return table, turnNone, deliver
	}
	if q, ok := l.relative.quarter(); ok {
		return q, turnInterfaceAngle, true
	}
	return table, turnTable, true
}

// frame checks one handed-over buffer and samples it into the box at the
// size and stride it came with, which need not be the size asked for: a
// camera may give its buffers another size, swap their sides, or change
// their size from one buffer to the next. read maps the buffer's first n
// bytes; it is called only once the layout is known to hold them. A
// buffer that cannot be read is an error that says why, in numbers.
func (f *avFrames) frame(l avLayout, read func(n int) []byte, boxW, boxH int) ([]byte, int, int, error) {
	n, quarter, err := l.check(f.width, f.height)
	if err != nil {
		return nil, 0, 0, err
	}
	turns, source, deliver := f.quarterTurns(l)
	if !deliver {
		return nil, 0, 0, nil
	}
	// The turns start from the sensor's own buffer. One the connection has
	// turned already needs that much less.
	turns = (turns - quarter + 4) % 4
	pix, w, h, err := f.sampler.Turned(read(n), l.width, l.height, l.stride, boxW, boxH, turns)
	if err == nil {
		f.inform(l, turns, source)
	}
	return pix, w, h, err
}

// check reports how many bytes from the buffer's start hold its rows, and
// the quarter turns the connection gave it, for a layout the bridge can
// read; otherwise an error saying what is wrong, against the size asked
// for. Its arithmetic cannot overflow.
func (l avLayout) check(askedW, askedH int) (n, quarter int, err error) {
	numbers := func(more string) string {
		return fmt.Sprintf("(asked for %dx%d, delivered %dx%d, pixel format %s%s)", askedW, askedH, l.width, l.height, fourCC(l.format), more)
	}
	switch {
	case l.lock != 0:
		return 0, 0, fmt.Errorf("ntcamera: AVFoundation could not lock the camera buffer for reading %s", numbers(fmt.Sprintf(", CVReturn %d", l.lock)))
	case l.format != fourCCBGRA:
		return 0, 0, fmt.Errorf("ntcamera: AVFoundation delivered pixel format %s, not 'BGRA' (asked for %dx%d, delivered %dx%d)", fourCC(l.format), askedW, askedH, l.width, l.height)
	case l.width < 1 || l.height < 1 || l.width > maxAVBufferSide || l.height > maxAVBufferSide:
		return 0, 0, fmt.Errorf("ntcamera: AVFoundation delivered an unusable buffer size %s", numbers(""))
	case l.stride < 4*l.width || l.stride > maxAVBufferBytes/l.height || l.size < l.stride*l.height:
		return 0, 0, fmt.Errorf("ntcamera: AVFoundation delivered an unusable row stride %s", numbers(fmt.Sprintf(", %d bytes a row, %d bytes in all", l.stride, l.size)))
	case l.unmapped:
		return 0, 0, fmt.Errorf("ntcamera: AVFoundation gave no address for the camera buffer %s", numbers(""))
	case l.rotation == avRotationNotFinite:
		return 0, 0, fmt.Errorf("ntcamera: AVFoundation turned the camera buffer by an angle that is not a finite number %s", numbers(""))
	case l.rotation%90 != 0:
		return 0, 0, fmt.Errorf("ntcamera: AVFoundation turned the camera buffer by %d degrees %s", l.rotation, numbers(""))
	}
	return l.stride * l.height, (l.rotation/90%4 + 4) % 4, nil
}

// fourCC writes a CoreVideo pixel format as its four characters in quotes,
// or in hexadecimal when they are not all printable.
func fourCC(code uint32) string {
	text, printable := fourCCChars(code)
	if !printable {
		return text
	}
	return "'" + text + "'"
}

// fourCCText is fourCC without the quotes.
func fourCCText(code uint32) string {
	text, _ := fourCCChars(code)
	return text
}

// fourCCChars returns a pixel format's four characters and true, or its
// number in hexadecimal and false when they are not all printable.
func fourCCChars(code uint32) (string, bool) {
	b := []byte{byte(code >> 24), byte(code >> 16), byte(code >> 8), byte(code)}
	for _, c := range b {
		if c < ' ' || c > '~' {
			return fmt.Sprintf("0x%08x", code), false
		}
	}
	return string(b), true
}
