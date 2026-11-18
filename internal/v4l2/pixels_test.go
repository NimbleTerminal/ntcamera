package v4l2

import (
	"bytes"
	"testing"
)

func TestPackedRGBA(t *testing.T) {
	// Two scanlines with two bytes of padding. The second line is red.
	for _, uyvy := range []bool{false, true} {
		src := []byte{16, 128, 235, 128, 99, 99, 81, 90, 81, 240}
		if uyvy {
			src = []byte{128, 16, 128, 235, 99, 99, 90, 81, 240, 81}
		}
		pix, w, h := packedRGBA(src, 2, 2, 6, uyvy, limited601, 4, 4)
		want := []byte{0, 0, 0, 255, 255, 255, 255, 255, 255, 0, 0, 255, 255, 0, 0, 255}
		if w != 2 || h != 2 || !bytes.Equal(pix, want) {
			t.Errorf("uyvy=%v: got %dx%d %v", uyvy, w, h, pix)
		}
		_, w, h = packedRGBA(src, 2, 2, 6, uyvy, limited601, 1, 2)
		if w != 1 || h != 1 {
			t.Errorf("scaled to %dx%d", w, h)
		}
	}
}

func TestNegotiatedColor(t *testing.T) {
	for _, tc := range []struct {
		space, encoding, quant uint32
		want                   matrix
	}{
		{8, 0, 0, limited601}, {3, 0, 0, limited709},
		{7, 0, 0, full601}, {8, 2, 1, full709},
	} {
		m, err := captureMatrix(tc.space, tc.encoding, tc.quant)
		if err != nil || m != tc.want {
			t.Errorf("unexpected matrix for %+v", tc)
		}
	}
	if _, err := captureMatrix(10, 0, 0); err == nil {
		t.Fatal("accepted BT.2020 as BT.601")
	}
}
