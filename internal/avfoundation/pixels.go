// Package avfoundation converts the packed BGRA samples delivered by AVFoundation.
package avfoundation

import "errors"

// RGBA samples a camera buffer into a box, preserving the aspect ratio.
func RGBA(src []byte, width, height, stride, boxW, boxH int) ([]byte, int, int, error) {
	return Turned(src, width, height, stride, boxW, boxH, 0)
}

// Turned samples a camera buffer turned clockwise by the given number of
// quarter turns, then fits the turned picture into the box, preserving its
// aspect ratio and never enlarging it. One or three turns swap the
// picture's width and height. The pixels are newly allocated. A src that
// does not hold the picture its size and stride describe (see Check) is an
// error; nothing past len(src) is read.
func Turned(src []byte, width, height, stride, boxW, boxH, turns int) ([]byte, int, int, error) {
	return new(Sampler).Turned(src, width, height, stride, boxW, boxH, turns)
}

// Sampler samples camera buffers as Turned does, into memory it keeps and
// reuses for the next frame while that is large enough. The pixels it
// returns are valid until its next call. The zero value is ready to use.
// It is not safe for concurrent use.
type Sampler struct {
	pix     []byte
	columns []int
}

// Turned is the package's Turned, into the Sampler's memory.
func (s *Sampler) Turned(src []byte, width, height, stride, boxW, boxH, turns int) ([]byte, int, int, error) {
	if turns < 0 {
		return nil, 0, 0, errors.New("invalid turn")
	}
	if err := Check(len(src), width, height, stride); err != nil {
		return nil, 0, 0, err
	}
	// Read only the bytes the layout covers, whatever lies past them.
	src = src[:len(src):len(src)]
	turns %= 4
	pw, ph := width, height
	if turns%2 == 1 {
		pw, ph = height, width
	}
	w, h := min(boxW, pw), min(boxH, ph)
	if w < 1 || h < 1 {
		return nil, 0, 0, errors.New("invalid output size")
	}
	if w*ph > h*pw {
		w = max(1, h*pw/ph)
	} else {
		h = max(1, w*ph/pw)
	}
	// The source offset of turned pixel (px, py) is row(py) + column(px).
	row := func(py int) int {
		switch turns {
		case 1:
			return 4 * py
		case 2:
			return (height - 1 - py) * stride
		case 3:
			return 4 * (width - 1 - py)
		}
		return py * stride
	}
	columns := grow(s.columns, w)
	s.columns = columns
	for x := range columns {
		px := x * pw / w
		switch turns {
		case 1:
			columns[x] = (height - 1 - px) * stride
		case 2:
			columns[x] = 4 * (width - 1 - px)
		case 3:
			columns[x] = px * stride
		default:
			columns[x] = 4 * px
		}
	}
	pix := grow(s.pix, w*h*4)
	s.pix = pix
	for y := range h {
		base, out := row(y*ph/h), pix[4*y*w:4*(y+1)*w]
		for x, column := range columns {
			p, o := src[base+column:base+column+3], out[4*x:4*x+4]
			o[0], o[1], o[2], o[3] = p[2], p[1], p[0], 255
		}
	}
	return pix, w, h, nil
}

// Check reports whether n bytes hold a packed BGRA picture of width by
// height pixels whose rows start stride bytes apart: four bytes a pixel,
// rows no shorter than their pixels, and every row's pixels inside the n
// bytes. The last row needs no padding. Its arithmetic cannot overflow.
func Check(n, width, height, stride int) error {
	if width < 1 || height < 1 {
		return errors.New("invalid picture size")
	}
	if width > n/4 || stride < 4*width {
		return errors.New("rows shorter than their pixels")
	}
	// (height-1)*stride + 4*width <= n, without overflow.
	if height-1 > (n-4*width)/stride {
		return errors.New("buffer shorter than its rows")
	}
	return nil
}

// grow returns buf with length n, reusing its memory when it is big enough.
func grow[T any](buf []T, n int) []T {
	if cap(buf) >= n {
		return buf[:n]
	}
	return make([]T, n)
}
