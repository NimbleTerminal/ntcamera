package ntcamera

import (
	"image"
	"strings"
)

// CaptureInfo is what a session's latest frame came from, in numbers only:
// nothing in it comes from the picture. It is for diagnosis, such as
// logging how a camera delivers its frames: what it holds, and how, may
// change between versions, so do not build behaviour on it. Only the iOS
// and iPadOS backend, which runs in the app's process, reports it.
type CaptureInfo struct {
	// Buffer is the camera buffer's size as AVFoundation delivered it,
	// before any turn or scaling.
	Buffer image.Point
	// PixelFormat is the buffer's CoreVideo pixel format as its four
	// characters, such as "BGRA", or in hexadecimal when they are not all
	// printable.
	PixelFormat string
	// ConnectionRotation is the degrees the video connection had turned
	// the buffer clockwise.
	ConnectionRotation int
	// InterfaceAngle is AVFoundation's rotation coordinator's angle for
	// the camera and the interface orientation (iOS 27 and later), and
	// HorizonAngle its horizon-level capture angle (iOS 17 and later), in
	// degrees clockwise from 0 to 359, as read: -1 where none was read,
	// before those versions or for a session without Upright, and -2 where
	// the angle read was not a finite number. They are reported whether or
	// not they set the turn: InterfaceAngle set it only when TurnSource is
	// TurnInterfaceAngle, which needs it within ten degrees of a quarter
	// turn, and HorizonAngle never does. For an external camera, whose
	// frames are not turned, they are what the coordinator reports, which
	// Apple documents as 0.
	InterfaceAngle, HorizonAngle int
	// Interface is the interface orientation the frame was turned for, a
	// UIInterfaceOrientation raw value: 1 portrait, 2 upside down, 3
	// landscape right, 4 landscape left, and 0 unknown or not read.
	Interface int
	// QuarterTurns is the clockwise quarter turns the frame was given from
	// the buffer as delivered, 0 to 3, after undoing the connection's turn.
	QuarterTurns int
	// TurnSource says where the turn for the interface came from.
	TurnSource TurnSource
}

// TurnSource says where an upright frame's turn came from.
type TurnSource int

const (
	// TurnNone is a frame not turned for the interface: a session without
	// Upright, or a camera that does not turn with the screen.
	TurnNone TurnSource = iota
	// TurnTable is the turn table, used before iOS 27 and wherever there
	// is no usable interface angle.
	TurnTable
	// TurnInterfaceAngle is the rotation coordinator's angle for the
	// interface orientation, on iOS 27 and later.
	TurnInterfaceAngle
)

func (s TurnSource) String() string {
	switch s {
	case TurnTable:
		return "table"
	case TurnInterfaceAngle:
		return "interface angle"
	}
	return "none"
}

// CaptureInfo returns what the session's latest frame came from, and false
// before its first frame, after Pause, Stop or Reconfigure until a frame of
// the new run arrives, and where the backend cannot say: only iOS and
// iPadOS report it. Poll it, for example once a second, to log how a
// camera delivers its frames. It is diagnostic; see CaptureInfo.
func (s *Session) CaptureInfo() (CaptureInfo, bool) {
	if s.signals == nil {
		return CaptureInfo{}, false
	}
	if p := s.signals.capture.Load(); p != nil {
		return *p, true
	}
	return CaptureInfo{}, false
}

// forget drops the numbers behind the last frame, as the camera stops or
// changes mode.
func (b *backendSignals) forget() {
	if b != nil {
		b.capture.Store(nil)
	}
}

// captureReporter is a backend that keeps the numbers behind its latest
// frame.
type captureReporter interface {
	captureInfo() (CaptureInfo, bool)
}

func (f *avFrames) captureInfo() (CaptureInfo, bool) { return f.info, f.informed }

// inform keeps the numbers behind a frame just delivered from l, turned by
// turns from source. It allocates only when the pixel format changes.
func (f *avFrames) inform(l avLayout, turns int, source turnSource) {
	pixels := f.info.PixelFormat
	if !f.informed || l.format != f.infoFormat {
		pixels = strings.Trim(fourCC(l.format), "'")
	}
	f.info = CaptureInfo{
		Buffer: image.Pt(l.width, l.height), PixelFormat: pixels, ConnectionRotation: l.rotation,
		InterfaceAngle: l.relative.reported(), HorizonAngle: l.horizon.reported(),
		Interface: int(l.orientation), QuarterTurns: turns, TurnSource: source.public(),
	}
	f.infoFormat, f.informed = l.format, true
}

// reported is the angle as CaptureInfo gives it: 0 to 359 degrees, -1 for
// none read, -2 for one that is not a finite number.
func (a avAngle) reported() int {
	switch {
	case !a.read:
		return -1
	case a.degrees == avRotationNotFinite:
		return -2
	}
	d := a.degrees % 360
	if d < 0 {
		d += 360
	}
	return d
}

func (s turnSource) public() TurnSource {
	switch s {
	case turnTable:
		return TurnTable
	case turnInterfaceAngle:
		return TurnInterfaceAngle
	}
	return TurnNone
}
