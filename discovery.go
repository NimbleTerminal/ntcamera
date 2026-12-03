package ntcamera

import (
	"image"

	"nimbleterminal.dev/ntcamera/internal/v4l2"
	"nimbleterminal.dev/ntmediabox"
)

// Device identifies a candidate camera node. ID is suitable for Mode.Device.
// Name is the display name from the operating system. Choose a camera by its
// Position, not its Name: names are for display and vary with the device and
// language.
type Device struct {
	ID, Name string
	// Position is where the camera points. It is PositionUnknown where the
	// system does not say, which includes every Linux camera.
	Position Position
}

// Position says where a camera sits and which way it points.
type Position int

const (
	// PositionUnknown is a camera whose system does not say where it is.
	PositionUnknown Position = iota
	// PositionFront is built into the screen side of a phone or tablet and
	// points at the person holding it.
	PositionFront
	// PositionBack is built into the back of a phone or tablet and points
	// away from the person holding it.
	PositionBack
	// PositionExternal is a camera that is not part of the device, such as
	// a USB camera or a Continuity Camera.
	PositionExternal
)

func (p Position) String() string {
	switch p {
	case PositionFront:
		return "front"
	case PositionBack:
		return "back"
	case PositionExternal:
		return "external"
	}
	return "unknown"
}

// FindDevice returns the first device in devices at the given position, in
// the order ListDevices gives them. On iOS and iPadOS, ListDevices lists the
// wide-angle cameras first, then ultra wide, telephoto and TrueDepth, then
// external ones, so FindDevice(devices, PositionFront) is the usual front
// camera, or the ultra wide front camera of an iPad that has no other.
// It reports false when no device is at that position or position is
// PositionUnknown.
func FindDevice(devices []Device, position Position) (Device, bool) {
	if position == PositionUnknown {
		return Device{}, false
	}
	for _, d := range devices {
		if d.Position == position {
			return d, true
		}
	}
	return Device{}, false
}

// ModeRange describes discrete or stepwise capture dimensions for one format.
// Both endpoints are inclusive. Min equals Max for discrete sizes.
type ModeRange = v4l2.ModeRange

func validRange(r ModeRange) bool {
	axis := func(lo, hi, step int) bool {
		return lo > 0 && lo <= hi && hi <= ntmediabox.MaxFrameSide && step > 0 && step <= ntmediabox.MaxFrameSide && (hi-lo)%step == 0
	}
	if !axis(r.Min.X, r.Max.X, r.Step.X) || !axis(r.Min.Y, r.Max.Y, r.Step.Y) {
		return false
	}
	if r.Format == "BGRA" {
		return r.Min == r.Max
	}
	return (r.Format == "YUYV" || r.Format == "UYVY") && r.Min.X%2 == 0 && (r.Min.X == r.Max.X || r.Step.X%2 == 0)
}

// ChooseMode picks the reported size nearest target in pixels. It preserves
// enumeration order for ties. The result can be passed directly to StartSession.
func ChooseMode(device string, ranges []ModeRange, target image.Point) (Mode, bool) {
	if target.X < 1 || target.Y < 1 {
		return Mode{}, false
	}
	target.X = min(target.X, ntmediabox.MaxFrameSide)
	target.Y = min(target.Y, ntmediabox.MaxFrameSide)
	nearest := func(v, lo, hi, step int) int {
		v = max(lo, min(hi, v))
		return lo + (v-lo+step/2)/step*step
	}
	bestDistance := int64(1) << 62
	var best Mode
	for _, r := range ranges {
		if !validRange(r) {
			continue
		}
		w := nearest(target.X, r.Min.X, r.Max.X, r.Step.X)
		h := nearest(target.Y, r.Min.Y, r.Max.Y, r.Step.Y)
		candidate := Mode{device, r.Format, w, h}
		if _, err := candidate.OpenRequest(true); err != nil {
			continue
		}
		dx, dy := int64(w-target.X), int64(h-target.Y)
		distance := dx*dx + dy*dy
		if distance < bestDistance {
			bestDistance = distance
			best = candidate
		}
	}
	return best, best.Format != ""
}
