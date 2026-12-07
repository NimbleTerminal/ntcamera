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

// The numbers ntcam_take_buffer reports about a buffer, by their place in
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
	avLayoutSlots
)

// avRotationNotFinite is the rotation the bridge reports for a connection
// whose angle is not a finite number. Capture.swift's rotationNotFinite is
// the same.
const avRotationNotFinite = -1 << 31

// avLayoutOf reads what ntcam_take_buffer reported: its numbers, whether it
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
}

// frame checks one handed-over buffer and samples it into the box at the
// size and stride it came with, which need not be the size asked for: a
// camera may give its buffers another size, swap their sides, or change
// their size from one buffer to the next. read maps the buffer's first n
// bytes; it is called only once the layout is known to hold them.
// orientation is the interface's, asked only for an upright frame. A
// buffer that cannot be read is an error that says why, in numbers.
func (f *avFrames) frame(l avLayout, read func(n int) []byte, orientation func() interfaceOrientation, boxW, boxH int) ([]byte, int, int, error) {
	n, quarter, err := l.check(f.width, f.height)
	if err != nil {
		return nil, 0, 0, err
	}
	o := interfaceUnknown
	if f.upright {
		o = orientation()
	}
	turns, deliver := frameTurns(f.upright, f.position, o)
	if !deliver {
		return nil, 0, 0, nil
	}
	// The turn table starts from the sensor's own buffer. One the
	// connection has turned already needs that much less.
	turns = (turns - quarter + 4) % 4
	return f.sampler.Turned(read(n), l.width, l.height, l.stride, boxW, boxH, turns)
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
	b := []byte{byte(code >> 24), byte(code >> 16), byte(code >> 8), byte(code)}
	for _, c := range b {
		if c < ' ' || c > '~' {
			return fmt.Sprintf("0x%08x", code)
		}
	}
	return "'" + string(b) + "'"
}
