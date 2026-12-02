package ntcamera

import (
	"image"
	"testing"

	"nimbleterminal.dev/ntmediabox"
)

// Compare ChooseMode against an exhaustive search over small, valid mode grids.
func FuzzChooseMode(f *testing.F) {
	f.Add(uint16(0), uint16(0), uint8(0), uint8(2), uint8(4), uint8(3), 5, 7)
	f.Add(uint16(2047), uint16(4095), uint8(3), uint8(0), uint8(0), uint8(0), 1, 1)
	f.Fuzz(func(t *testing.T, xOrigin, yOrigin uint16, xStep, yStep, columns, rows uint8, x, y int) {
		step := image.Pt(2*(1+int(xStep%8)), 1+int(yStep%8))
		const limit = ntmediabox.MaxFrameSide
		lo := image.Pt(2*(1+int(xOrigin)%(limit/2)), 1+int(yOrigin)%limit)
		hi := lo.Add(image.Pt(min(int(columns%16), (limit-lo.X)/step.X)*step.X, min(int(rows%16), (limit-lo.Y)/step.Y)*step.Y))
		r := ModeRange{Format: "YUYV", Min: lo, Max: hi, Step: step}
		tie := r
		tie.Format = "UYVY"
		invalid := r
		invalid.Step.X = 0
		got, ok := ChooseMode("video0", []ModeRange{invalid, r, tie}, image.Pt(x, y))
		if x < 1 || y < 1 {
			if ok {
				t.Fatalf("selected %+v for nonpositive target (%d,%d)", got, x, y)
			}
			return
		}
		if !ok || got.Device != "video0" || got.Format != r.Format || got.Width < lo.X || got.Width > hi.X || got.Height < lo.Y || got.Height > hi.Y || (got.Width-lo.X)%step.X != 0 || (got.Height-lo.Y)%step.Y != 0 {
			t.Fatalf("selected %+v (ok=%v) outside mode grid %+v", got, ok, r)
		}
		// Clamping to the grid bounds preserves nearest points and avoids overflow.
		x, y = max(lo.X, min(x, hi.X)), max(lo.Y, min(y, hi.Y))
		distance := func(w, h int) int { return (w-x)*(w-x) + (h-y)*(h-y) }
		for w := lo.X; w <= hi.X; w += step.X {
			for h := lo.Y; h <= hi.Y; h += step.Y {
				if distance(w, h) < distance(got.Width, got.Height) {
					t.Fatalf("(%d,%d) is closer to (%d,%d) than %+v", w, h, x, y, got)
				}
			}
		}
	})
}

// AVFoundation reports discrete sizes. Preserve discovery order on ties and
// ignore stepwise BGRA ranges, even when they contain the exact target.
func FuzzChooseAVFoundationMode(f *testing.F) {
	f.Add(uint16(639), uint16(481), uint16(641), uint16(481), 640, 481)
	f.Add(uint16(0), uint16(1), uint16(4097), uint16(2), 1, 1)
	f.Fuzz(func(t *testing.T, w1, h1, w2, h2 uint16, x, y int) {
		sizes := []image.Point{image.Pt(int(w1), int(h1)), image.Pt(int(w2), int(h2))}
		ranges := []ModeRange{{Format: "BGRA", Min: image.Pt(1, 1), Max: image.Pt(4096, 4096), Step: image.Pt(1, 1)}}
		var want Mode
		var best int64
		for _, size := range sizes {
			ranges = append(ranges, ModeRange{Format: "BGRA", Min: size, Max: size, Step: image.Pt(1, 1)})
			if x < 1 || y < 1 || size.X < 1 || size.Y < 1 || size.X > ntmediabox.MaxFrameSide || size.Y > ntmediabox.MaxFrameSide {
				continue
			}
			dx, dy := int64(size.X-min(x, ntmediabox.MaxFrameSide)), int64(size.Y-min(y, ntmediabox.MaxFrameSide))
			distance := dx*dx + dy*dy
			if want.Format == "" || distance < best {
				want = Mode{Device: "default", Format: "BGRA", Width: size.X, Height: size.Y}
				best = distance
			}
		}
		got, ok := ChooseMode("default", ranges, image.Pt(x, y))
		if got != want || ok != (want.Format != "") {
			t.Fatalf("ChooseMode(%v, %d×%d) = %+v, %t; want %+v", sizes, x, y, got, ok, want)
		}
	})
}
