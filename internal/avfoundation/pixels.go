// Package avfoundation converts the packed BGRA samples delivered by AVFoundation.
package avfoundation

import "errors"

// RGBA samples a validated camera buffer into a box, preserving the aspect ratio.
func RGBA(src []byte, width, height, stride, boxW, boxH int) ([]byte, int, int, error) {
	w, h := min(boxW, width), min(boxH, height)
	if w < 1 || h < 1 {
		return nil, 0, 0, errors.New("invalid output size")
	}
	if w*height > h*width {
		w = max(1, h*width/height)
	} else {
		h = max(1, w*height/width)
	}
	pix := make([]byte, w*h*4)
	for y := range h {
		row := y * height / h * stride
		for x := range w {
			i, j := row+4*(x*width/w), 4*(y*w+x)
			pix[j], pix[j+1], pix[j+2], pix[j+3] = src[i+2], src[i+1], src[i], 255
		}
	}
	return pix, w, h, nil
}
