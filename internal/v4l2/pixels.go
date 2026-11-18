package v4l2

import "fmt"

// Fixed point Y'CbCr to RGB matrix, scaled by 256.
type matrix struct{ black, y, rCr, gCb, gCr, bCb int }

var (
	limited601 = matrix{16, 298, 409, 100, 208, 516}
	full601    = matrix{0, 256, 359, 88, 183, 454}
	limited709 = matrix{16, 298, 459, 55, 136, 541}
	full709    = matrix{0, 256, 403, 48, 120, 475}
)

func captureMatrix(space, encoding, quantization uint32) (matrix, error) {
	// V4L2_MAP_YCBCR_ENC_DEFAULT and V4L2_MAP_QUANTIZATION_DEFAULT
	// from linux/videodev2.h. Refuse encodings outside these two matrices.
	if encoding == 0 {
		switch space {
		case 3, 12: // REC709, DCI_P3
			encoding = 2
		case 0, 1, 4, 5, 6, 7, 8, 9: // default, SD, JPEG, sRGB, opRGB
			encoding = 1
		}
	}
	if quantization > 2 {
		return matrix{}, fmt.Errorf("v4l2: unsupported quantization %d", quantization)
	}
	full := quantization == 1 || (quantization == 0 && space == 7) // JPEG
	switch encoding {
	case 1, 5: // 601, SYCC
		if full {
			return full601, nil
		}
		return limited601, nil
	case 2: // 709
		if full {
			return full709, nil
		}
		return limited709, nil
	default:
		return matrix{}, fmt.Errorf("v4l2: unsupported color space %d, encoding %d", space, encoding)
	}
}

// packedRGBA samples a validated packed 4:2:2 buffer into the requested box.
func packedRGBA(src []byte, width, height, stride int, uyvy bool, m matrix, boxW, boxH int) ([]byte, int, int) {
	w, h := min(width, boxW), min(height, boxH)
	if w*height > h*width {
		w = max(1, width*h/height)
	} else {
		h = max(1, height*w/width)
	}
	pix := make([]byte, w*h*4)
	yOffset := 0
	if uyvy {
		yOffset = 1
	}
	for y := range h {
		row := (y * height / h) * stride
		for x := range w {
			sx := x * width / w
			pair := row + (sx&^1)*2
			luma := (int(src[pair+(sx%2)*2+yOffset]) - m.black) * m.y
			cb := int(src[pair+1-yOffset]) - 128
			cr := int(src[pair+3-yOffset]) - 128
			i := (y*w + x) * 4
			pix[i] = component(luma + m.rCr*cr)
			pix[i+1] = component(luma - m.gCb*cb - m.gCr*cr)
			pix[i+2] = component(luma + m.bCb*cb)
			pix[i+3] = 255
		}
	}
	return pix, w, h
}

func component(value int) byte { return byte(min(255, max(0, (value+128)>>8))) }
