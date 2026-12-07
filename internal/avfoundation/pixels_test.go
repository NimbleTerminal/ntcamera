package avfoundation

import "testing"

func TestRGBAWithPaddedRows(t *testing.T) {
	src := []byte{
		3, 2, 1, 0, 6, 5, 4, 0, 123, 123, 123, 123,
		9, 8, 7, 0, 12, 11, 10, 0, 123, 123, 123, 123,
	}
	pix, w, h, err := RGBA(src, 2, 2, 12, 8, 2)
	if err != nil || w != 2 || h != 2 || string(pix) != string([]byte{1, 2, 3, 255, 4, 5, 6, 255, 7, 8, 9, 255, 10, 11, 12, 255}) {
		t.Fatalf("unexpected conversion %v, %dx%d, %v", pix, w, h, err)
	}
	pix, w, h, err = RGBA(src, 2, 2, 12, 1, 2)
	if err != nil || w != 1 || h != 1 || string(pix) != string([]byte{1, 2, 3, 255}) {
		t.Fatalf("unexpected resize %v, %dx%d, %v", pix, w, h, err)
	}
}

// pattern is a BGRA picture whose pixel (x, y) holds B=x, G=y, R=7, with
// rows padded by pad bytes of junk.
func pattern(width, height, pad int) ([]byte, int) {
	stride := width*4 + pad
	src := make([]byte, stride*height)
	for i := range src {
		src[i] = 0xEE
	}
	for y := range height {
		for x := range width {
			i := y*stride + 4*x
			src[i], src[i+1], src[i+2], src[i+3] = byte(x), byte(y), 7, 0
		}
	}
	return src, stride
}

// source returns which source pixel an output RGBA pixel came from.
func source(pix []byte, w, x, y int) (int, int) {
	i := 4 * (y*w + x)
	if pix[i] != 7 || pix[i+3] != 255 {
		panic("pixel was not converted from the pattern")
	}
	return int(pix[i+2]), int(pix[i+1])
}

func TestTurnedFullSize(t *testing.T) {
	const width, height = 5, 3
	src, stride := pattern(width, height, 8)
	// Where output pixel (x, y) of a picture turned clockwise comes from.
	from := map[int]func(x, y int) (int, int){
		0: func(x, y int) (int, int) { return x, y },
		1: func(x, y int) (int, int) { return y, height - 1 - x },
		2: func(x, y int) (int, int) { return width - 1 - x, height - 1 - y },
		3: func(x, y int) (int, int) { return width - 1 - y, x },
	}
	for turns := range 4 {
		pw, ph := width, height
		if turns%2 == 1 {
			pw, ph = height, width
		}
		pix, w, h, err := Turned(src, width, height, stride, 64, 64, turns)
		if err != nil || w != pw || h != ph || len(pix) != w*h*4 {
			t.Fatalf("turns %d: %dx%d (%d bytes), %v; want %dx%d", turns, w, h, len(pix), err, pw, ph)
		}
		for y := range h {
			for x := range w {
				sx, sy := source(pix, w, x, y)
				wx, wy := from[turns](x, y)
				if sx != wx || sy != wy {
					t.Fatalf("turns %d: output (%d,%d) came from (%d,%d), want (%d,%d)", turns, x, y, sx, sy, wx, wy)
				}
			}
		}
	}
	// One clockwise quarter turn puts the source's top-left corner at the
	// top right, as a portrait phone's back camera needs.
	pix, w, _, _ := Turned(src, width, height, stride, 64, 64, 1)
	if x, y := source(pix, w, w-1, 0); x != 0 || y != 0 {
		t.Fatalf("top right came from (%d,%d)", x, y)
	}
}

func TestTurnedFitsTheBox(t *testing.T) {
	src, stride := pattern(8, 4, 0)
	for _, c := range []struct {
		turns, boxW, boxH, w, h int
	}{
		{0, 8, 4, 8, 4},
		{1, 8, 4, 2, 4},     // a portrait picture in a landscape box shrinks
		{1, 8, 8, 4, 8},     // a square box holds it whole
		{1, 100, 100, 4, 8}, // never enlarged
		{3, 2, 8, 2, 4},
		{2, 4, 4, 4, 2},
		{5, 8, 8, 4, 8}, // turns count modulo four
	} {
		pix, w, h, err := Turned(src, 8, 4, stride, c.boxW, c.boxH, c.turns)
		if err != nil || w != c.w || h != c.h || len(pix) != w*h*4 {
			t.Errorf("turns %d into %dx%d: %dx%d, %v; want %dx%d", c.turns, c.boxW, c.boxH, w, h, err, c.w, c.h)
		}
	}
	if _, _, _, err := Turned(src, 8, 4, stride, 0, 4, 1); err == nil {
		t.Error("accepted an empty box")
	}
	if _, _, _, err := Turned(src, 8, 4, stride, 4, 4, -1); err == nil {
		t.Error("accepted negative turns")
	}
}

// A Sampler gives the same pixels as Turned, in memory it keeps for the
// next frame while that is large enough.
func TestSamplerReusesItsMemory(t *testing.T) {
	src, stride := pattern(8, 4, 4)
	var s Sampler
	first, w, h, err := s.Turned(src, 8, 4, stride, 8, 8, 1)
	if err != nil || w != 4 || h != 8 {
		t.Fatalf("%dx%d, %v", w, h, err)
	}
	want, _, _, _ := Turned(src, 8, 4, stride, 8, 8, 1)
	if string(first) != string(want) {
		t.Fatal("a Sampler's pixels differ from Turned's")
	}
	again, _, _, _ := s.Turned(src, 8, 4, stride, 8, 8, 0)
	if &again[0] != &first[0] {
		t.Fatal("the same size took new memory")
	}
	if want, _, _, _ := Turned(src, 8, 4, stride, 8, 8, 0); string(again) != string(want) {
		t.Fatal("reused memory holds the wrong pixels")
	}
	smaller, w, h, _ := s.Turned(src, 8, 4, stride, 4, 4, 0)
	if &smaller[0] != &first[0] || len(smaller) != w*h*4 {
		t.Fatalf("a smaller frame took new memory or the wrong length: %d bytes for %dx%d", len(smaller), w, h)
	}
	if _, _, _, err := s.Turned(src, 8, 4, stride, 0, 4, 0); err == nil {
		t.Fatal("accepted an empty box")
	}
}

// A buffer that does not hold the rows its size and stride describe, or a
// size or stride that cannot be a picture, is an error, never a read past
// the buffer or a panic, whichever way the picture is turned.
func TestSamplerRejectsBuffersItCannotRead(t *testing.T) {
	src, stride := pattern(8, 4, 4) // 4 rows of 36 bytes
	huge := int(^uint(0) >> 1)
	for _, c := range []struct {
		name                         string
		src                          []byte
		width, height, stride, boxes int
	}{
		{"one byte short", src[:len(src)-stride+8*4-1], 8, 4, stride, 0},
		{"a row short", src[:len(src)-stride], 8, 4, stride, 0},
		{"empty", nil, 8, 4, stride, 0},
		{"taller than the buffer", src, 8, 5, stride, 0},
		{"wider than its rows", src, 10, 4, stride, 0},
		{"stride below the width", src, 8, 4, 8*4 - 1, 0},
		{"zero stride", src, 8, 4, 0, 0},
		{"negative stride", src, 8, 4, -stride, 0},
		{"zero width", src, 0, 4, stride, 0},
		{"zero height", src, 8, 0, stride, 0},
		{"negative width", src, -8, 4, stride, 0},
		{"negative height", src, 8, -4, stride, 0},
		{"width that overflows a row", src, huge/2 + 1, 4, stride, 0},
		{"stride that overflows the rows", src, 8, 4, huge/3 + 1, 0},
		{"height that overflows the rows", src, 8, huge/stride + 2, stride, 0},
	} {
		for turns := range 4 {
			var s Sampler
			pix, w, h, err := func() (pix []byte, w, h int, err error) {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s, %d turns: panicked: %v", c.name, turns, r)
					}
				}()
				return s.Turned(c.src, c.width, c.height, c.stride, 64, 64, turns)
			}()
			if err == nil {
				t.Errorf("%s, %d turns: accepted, giving %dx%d (%d bytes)", c.name, turns, w, h, len(pix))
			}
		}
	}
	// The last row needs only its pixels, not its padding.
	if _, _, _, err := Turned(src[:len(src)-4], 8, 4, stride, 8, 4, 0); err != nil {
		t.Fatalf("a buffer without the last row's padding: %v", err)
	}
}

func BenchmarkTurned(b *testing.B) {
	src, stride := pattern(1920, 1080, 64)
	for turns := range 2 {
		b.Run([]string{"landscape", "portrait"}[turns], func(b *testing.B) {
			for b.Loop() {
				if _, _, _, err := Turned(src, 1920, 1080, stride, 1920, 1920, turns); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkSampler(b *testing.B) {
	src, stride := pattern(1920, 1080, 64)
	var s Sampler
	b.ReportAllocs()
	for b.Loop() {
		if _, _, _, err := s.Turned(src, 1920, 1080, stride, 1920, 1920, 1); err != nil {
			b.Fatal(err)
		}
	}
}
