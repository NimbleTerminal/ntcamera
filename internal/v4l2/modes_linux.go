//go:build linux && !android && (amd64 || arm64)

package v4l2

import (
	"encoding/binary"
	"errors"
	"unsafe"

	"golang.org/x/sys/unix"
)

type formatDescription struct {
	Index, Type, Flags uint32
	Description        [32]byte
	FourCC             uint32
	Reserved           [4]uint32
}
type frameSize struct {
	Index, FourCC, Kind uint32
	Dimensions          [6]uint32
	Reserved            [2]uint32
}

var (
	_ [64]byte = [unsafe.Sizeof(formatDescription{})]byte{}
	_ [44]byte = [unsafe.Sizeof(frameSize{})]byte{}
)

// Some drivers implement TRY_FMT but omit frame-size enumeration. Query a
// preview-sized candidate without allocating buffers or changing device state.
func (d *Device) tryPreviewSize(code uint32, pixelFormat string) (ModeRange, bool, error) {
	trial := format{Type: videoCapture, FourCC: code, Width: 640, Height: 480, Field: 1}
	err := ioctl(d, iocRW, 64, &trial)
	if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EINVAL) {
		return ModeRange{}, false, nil
	}
	if err != nil || trial.FourCC != code || trial.Field != 1 {
		return ModeRange{}, false, err
	}
	r, ok := captureRange(pixelFormat, trial.Width, trial.Width, 1, trial.Height, trial.Height, 1)
	return r, ok, nil
}

// Modes enumerates without configuring the device or allocating capture buffers.
func (d *Device) Modes() ([]ModeRange, error) {
	if err := d.checkCapture(); err != nil {
		return nil, err
	}
	var modes []ModeRange
	for i := uint32(0); i < 256; i++ {
		f := formatDescription{Index: i, Type: videoCapture}
		err := ioctl(d, iocRW, 2, &f)
		if errors.Is(err, unix.EINVAL) {
			if len(modes) > 512 {
				return nil, errors.New("v4l2: too many frame sizes")
			}
			return modes, nil
		}
		if err != nil {
			return nil, err
		}
		var code [4]byte
		binary.LittleEndian.PutUint32(code[:], f.FourCC)
		pixelFormat := string(code[:])
		if pixelFormat != "YUYV" && pixelFormat != "UYVY" {
			continue
		}
		for j := uint32(0); ; j++ {
			s := frameSize{Index: j, FourCC: f.FourCC}
			err := ioctl(d, iocRW, 74, &s)
			if j == 0 && (errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTTY)) {
				r, ok, err := d.tryPreviewSize(f.FourCC, pixelFormat)
				if err != nil {
					return nil, err
				}
				if ok {
					modes = append(modes, r)
				}
				break
			}
			if errors.Is(err, unix.EINVAL) {
				break
			}
			if err != nil {
				return nil, err
			}
			if j >= 512 || len(modes) >= 512 {
				return nil, errors.New("v4l2: too many frame sizes")
			}
			a := s.Dimensions
			switch s.Kind {
			case 1: // DISCRETE
				a = [6]uint32{a[0], a[0], 1, a[1], a[1], 1}
			case 2: // CONTINUOUS
				a[2], a[5] = 1, 1
			case 3: // STEPWISE
			default:
				return nil, errors.New("v4l2: unknown frame size type")
			}
			r, ok := captureRange(pixelFormat, a[0], a[1], a[2], a[3], a[4], a[5])
			if ok {
				modes = append(modes, r)
			}
			if s.Kind != 1 {
				break
			}
		}
	}
	return nil, errors.New("v4l2: too many capture formats")
}
