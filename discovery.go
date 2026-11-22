package ntcamera

import (
	"image"

	"nimbleterminal.dev/ntcamera/internal/v4l2"
	"nimbleterminal.dev/ntmediabox"
)

// Device identifies a candidate camera node. ID is suitable for Mode.Device.
// Name is the display name from the operating system.
type Device struct {
	ID, Name string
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
