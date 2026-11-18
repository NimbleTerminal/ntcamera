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
