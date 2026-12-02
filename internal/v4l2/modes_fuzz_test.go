package v4l2

import "testing"

// Compare clipping and parity filtering to the actual points on each axis.
func FuzzCaptureRange(f *testing.F) {
	f.Add(uint32(1), uint32(5000), uint32(3), uint32(2), uint32(4000), uint32(17))
	f.Add(uint32(4096), ^uint32(0), ^uint32(0), uint32(4096), uint32(4096), uint32(1))
	f.Fuzz(func(t *testing.T, w1, w2, ws, h1, h2, hs uint32) {
		r, ok := captureRange("UYVY", w1, w2, ws, h1, h2, hs)
		axis := func(lo, hi, step uint32, even bool) []int {
			var points []int
			if lo == 0 || step == 0 {
				return nil
			}
			for i := uint64(lo); i <= uint64(min(hi, 4096)); i += uint64(step) {
				if !even || i%2 == 0 {
					points = append(points, int(i))
				}
			}
			return points
		}
		widths, heights := axis(w1, w2, ws, true), axis(h1, h2, hs, false)
		if ok != (len(widths) > 0 && len(heights) > 0) {
			t.Fatalf("unexpected validity %t for %+v", ok, r)
		}
		if !ok {
			return
		}
		check := func(points []int, lo, hi, step int) {
			t.Helper()
			expectedStep := 1
			if len(points) > 1 {
				expectedStep = points[1] - points[0]
			}
			if lo != points[0] || hi != points[len(points)-1] || step != expectedStep {
				t.Fatalf("unexpected grid %d..%d by %d for %v", lo, hi, step, points)
			}
		}
		check(widths, r.Min.X, r.Max.X, r.Step.X)
		check(heights, r.Min.Y, r.Max.Y, r.Step.Y)
	})
}
