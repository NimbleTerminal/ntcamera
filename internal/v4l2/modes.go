package v4l2

import "image"

// ModeRange describes the inclusive grid of capture sizes for one pixel format.
// Min equals Max for a discrete size. Step is positive on both axes.
type ModeRange struct {
	Format         string
	Min, Max, Step image.Point
}

// Limit the driver grid to encodable dimensions and even packed 4:2:2 widths.
// Keep the original grid origin when clipping or removing odd widths.
func captureRange(format string, minW, maxW, stepW, minH, maxH, stepH uint32) (ModeRange, bool) {
	axis := func(lo, hi, step uint32, even bool) (int, int, int, bool) {
		first, last, stride := int64(lo), min(int64(hi), 4096), int64(step)
		if stride == 0 || first == 0 || first > last {
			return 0, 0, 0, false
		}
		if even {
			if first%2 != 0 {
				if stride%2 == 0 {
					return 0, 0, 0, false
				}
				first += stride
			}
			if stride%2 != 0 {
				stride *= 2
			}
		}
		if first > last {
			return 0, 0, 0, false
		}
		last = first + (last-first)/stride*stride
		if first == last {
			stride = 1
		}
		return int(first), int(last), int(stride), true
	}
	firstW, lastW, stepWidth, ok := axis(minW, maxW, stepW, true)
	firstH, lastH, stepHeight, valid := axis(minH, maxH, stepH, false)
	return ModeRange{format, image.Pt(firstW, firstH), image.Pt(lastW, lastH), image.Pt(stepWidth, stepHeight)}, ok && valid
}
