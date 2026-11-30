//go:build linux && !android && (amd64 || arm64)

// Package v4l2 captures single-planar packed video from a borrowed V4L2 fd.
package v4l2

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// These are the 64-bit asm-generic linux/videodev2.h layouts and _IOC
// directions used by amd64 and arm64. Keep other ABIs behind their own tags.
const (
	videoCapture        = 1
	memoryMmap          = 1
	bufferCount         = 4
	maxBuffers          = 16
	maxBufferBytes      = 64 << 20
	maxTotalBufferBytes = 256 << 20
	iocRead             = 2
	iocWrite            = 1
	iocRW               = iocRead | iocWrite
)

type capability struct {
	Driver                    [16]byte
	Card, Bus                 [32]byte
	Version, Caps, DeviceCaps uint32
	Reserved                  [3]uint32
}

type format struct {
	Type, _                                                   uint32
	Width, Height, FourCC, Field, Stride, Size                uint32
	ColorSpace, Priv, Flags, Encoding, Quantization, Transfer uint32
	Rest                                                      [152]byte // remaining bytes of the aligned 200-byte fmt union
}

type requestBuffers struct {
	Count, Type, Memory, Capabilities, FlagsAndReserved uint32
}

type buffer struct {
	Index, Type, Used, Flags, Field, _ uint32
	Timestamp                          [2]int64
	Timecode                           [16]byte
	Sequence, Memory                   uint32
	Offset                             uint64 // m union (m.offset is its first u32)
	Length, Reserved2, RequestFD, _    uint32
}

// The structure size is embedded in each ioctl number. Fail the build if a
// layout change would silently select a different ioctl.
var (
	_ [104]byte = [unsafe.Sizeof(capability{})]byte{}
	_ [208]byte = [unsafe.Sizeof(format{})]byte{}
	_ [20]byte  = [unsafe.Sizeof(requestBuffers{})]byte{}
	_ [88]byte  = [unsafe.Sizeof(buffer{})]byte{}
)

func ioctl[T any](d *Device, direction, number uintptr, arg *T) error {
	request := direction<<30 | unsafe.Sizeof(*arg)<<16 | 'V'<<8 | number
	return d.control(d.fd, request, unsafe.Pointer(arg))
}

func deviceControl(fd int, request uintptr, arg unsafe.Pointer) error {
	for {
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), request, uintptr(arg))
		if errno == 0 {
			return nil
		}
		if errno != unix.EINTR {
			return fmt.Errorf("v4l2 ioctl %d: %w", request&0xff, errno)
		}
	}
}

type Device struct {
	fd                    int
	control               func(int, uintptr, unsafe.Pointer) error
	maps                  [][]byte
	allocated, streaming  bool
	width, height, stride int
	uyvy                  bool
	color                 matrix
	clock                 func() time.Duration
	timing                Timing
	dropped               uint64
	sequence              uint32
	sequenced             bool
}

func New(fd int) *Device { return &Device{fd: fd, control: deviceControl, clock: monotonic} }

func monotonic() time.Duration {
	var now unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &now) != nil {
		return 0
	}
	return time.Duration(now.Nano())
}

// Timing describes the frame that Frame last returned.
type Timing struct {
	// Time is a CLOCK_MONOTONIC reading.
	Time time.Duration
	// Captured reports that Time is the driver's timestamp for the frame.
	// Otherwise it is the clock read when the frame was dequeued, because
	// the driver named another clock or gave an implausible value.
	Captured bool
	// Dropped counts frames since Start that the camera produced and Frame
	// did not return: gaps in the driver's sequence, damaged buffers, and
	// frames superseded by a newer one.
	Dropped uint64
}

// Timing returns the timing of the last frame. Nothing sends it to the host
// yet.
func (d *Device) Timing() Timing { return d.timing }

// maxTimestampAge bounds how old a driver timestamp may be at dequeue. A
// wall-clock value mislabeled as monotonic falls far outside it.
const maxTimestampAge = 5 * time.Second

func (d *Device) frameTime(b buffer) (time.Duration, bool) {
	now := d.clock()
	if b.Flags&0xe000 != 0x2000 { // V4L2_BUF_FLAG_TIMESTAMP_MONOTONIC
		return now, false
	}
	seconds, micros := b.Timestamp[0], b.Timestamp[1]
	if seconds < 0 || seconds > int64(now/time.Second) || micros < 0 || micros >= 1e6 {
		return now, false
	}
	stamp := time.Duration(seconds)*time.Second + time.Duration(micros)*time.Microsecond
	if stamp > now || now-stamp > maxTimestampAge {
		return now, false
	}
	return stamp, true
}

// countSequence adds the frames the driver skipped before this buffer. The
// sequence includes frames the driver dropped. A count that goes backwards
// is a restart.
func (d *Device) countSequence(b buffer) {
	if gap := b.Sequence - d.sequence; d.sequenced && gap > 1 && gap < 1<<31 {
		d.dropped += uint64(gap - 1)
	}
	d.sequence, d.sequenced = b.Sequence, true
}

func (d *Device) checkCapture() error {
	var caps capability
	if err := ioctl(d, iocRead, 0, &caps); err != nil { // QUERYCAP
		return err
	}
	flags := caps.Caps
	if flags&0x80000000 != 0 { // DEVICE_CAPS
		flags = caps.DeviceCaps
	}
	if flags&1 == 0 || flags&0x04000000 == 0 {
		return errors.New("v4l2: single-plane streaming capture required")
	}
	return nil
}

func (d *Device) Start(pixelFormat string, width, height int) (err error) {
	if err := d.checkCapture(); err != nil {
		return err
	}
	if (pixelFormat != "YUYV" && pixelFormat != "UYVY") || width < 2 || width%2 != 0 || height < 1 || width > 4096 || height > 4096 {
		return errors.New("v4l2: invalid packed capture mode")
	}
	fourcc := uint32(pixelFormat[0]) | uint32(pixelFormat[1])<<8 | uint32(pixelFormat[2])<<16 | uint32(pixelFormat[3])<<24
	f := format{Type: videoCapture, Width: uint32(width), Height: uint32(height), FourCC: fourcc, Field: 1, Priv: 0xfeedcafe} // FIELD_NONE
	if err := ioctl(d, iocRW, 5, &f); err != nil {                                                                            // S_FMT
		return err
	}
	if f.FourCC != fourcc || f.Width != uint32(width) || f.Height != uint32(height) || f.Field != 1 {
		return fmt.Errorf("v4l2: driver did not accept progressive %s %dx%d", pixelFormat, width, height)
	}
	if f.Stride < f.Width*2 || uint64(f.Stride)*uint64(f.Height) > maxBufferBytes || f.Size > maxBufferBytes {
		return errors.New("v4l2: invalid negotiated buffer dimensions")
	}
	// Extended pixel format fields are valid only when the driver sets priv.
	if f.Priv != 0xfeedcafe {
		f.Encoding, f.Quantization = 0, 0
	}
	d.color, err = captureMatrix(f.ColorSpace, f.Encoding, f.Quantization)
	if err != nil {
		return err
	}
	d.width, d.height, d.stride, d.uyvy = width, height, int(f.Stride), pixelFormat == "UYVY"
	d.timing, d.dropped, d.sequenced = Timing{}, 0, false

	req := requestBuffers{Count: bufferCount, Type: videoCapture, Memory: memoryMmap}
	if err := ioctl(d, iocRW, 8, &req); err != nil { // REQBUFS
		return err
	}
	d.allocated = true
	defer func() {
		if err != nil {
			err = errors.Join(err, d.Release())
		}
	}()
	if req.Count < 1 || req.Count > maxBuffers {
		return errors.New("v4l2: invalid buffer count")
	}
	var totalBytes uint64
	for i := range req.Count {
		b := buffer{Index: i, Type: videoCapture, Memory: memoryMmap}
		if err := ioctl(d, iocRW, 9, &b); err != nil { // QUERYBUF
			return err
		}
		totalBytes += uint64(b.Length)
		if b.Length < uint32(d.stride*(height-1)+2*width) || b.Length > maxBufferBytes || totalBytes > maxTotalBufferBytes {
			return errors.New("v4l2: invalid mapping length")
		}
		data, err := unix.Mmap(d.fd, int64(uint32(b.Offset)), int(b.Length), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		if err != nil {
			return err
		}
		d.maps = append(d.maps, data)
		if err := d.queue(i); err != nil {
			return err
		}
	}
	kind := uint32(videoCapture)
	if err := ioctl(d, iocWrite, 18, &kind); err != nil { // STREAMON
		return err
	}
	d.streaming = true
	return nil
}

func (d *Device) queue(index uint32) error {
	b := buffer{Index: index, Type: videoCapture, Memory: memoryMmap}
	return ioctl(d, iocRW, 15, &b) // QBUF
}

func (d *Device) Frame(w, h int) ([]byte, int, int, error) {
	var latest buffer
	ready := false
	for range len(d.maps) {
		b := buffer{Type: videoCapture, Memory: memoryMmap}
		if err := ioctl(d, iocRW, 17, &b); err != nil { // DQBUF on O_NONBLOCK fd
			if errors.Is(err, unix.EAGAIN) {
				break
			}
			return nil, 0, 0, err
		}
		if int(b.Index) >= len(d.maps) {
			return nil, 0, 0, errors.New("v4l2: invalid dequeued index")
		}
		d.countSequence(b)
		if b.Flags&0x40 != 0 { // V4L2_BUF_FLAG_ERROR: drop damaged sample
			d.dropped++
			if err := d.queue(b.Index); err != nil {
				return nil, 0, 0, err
			}
			continue
		}
		if int(b.Used) > len(d.maps[b.Index]) || int(b.Used) < (d.height-1)*d.stride+2*d.width {
			return nil, 0, 0, errors.New("v4l2: invalid dequeued payload length")
		}
		if ready {
			d.dropped++
			if err := d.queue(latest.Index); err != nil {
				return nil, 0, 0, err
			}
		}
		latest, ready = b, true
	}
	if !ready {
		return nil, 0, 0, nil
	}
	d.timing.Time, d.timing.Captured = d.frameTime(latest)
	d.timing.Dropped = d.dropped
	pix, fw, fh := packedRGBA(d.maps[latest.Index][:latest.Used], d.width, d.height, d.stride, d.uyvy, d.color, w, h)
	return pix, fw, fh, d.queue(latest.Index)
}

func (d *Device) Release() error {
	var err error
	if d.streaming {
		kind := uint32(videoCapture)
		err = ioctl(d, iocWrite, 19, &kind) // STREAMOFF
		d.streaming = err != nil
	}
	remaining := d.maps[:0]
	for _, data := range d.maps {
		if unmapErr := unix.Munmap(data); unmapErr != nil {
			err = errors.Join(err, unmapErr)
			remaining = append(remaining, data)
		}
	}
	clear(d.maps[len(remaining):])
	d.maps = remaining
	if d.allocated {
		req := requestBuffers{Type: videoCapture, Memory: memoryMmap}
		freeErr := ioctl(d, iocRW, 8, &req)
		d.allocated = freeErr != nil
		if freeErr == nil {
			d.streaming = false
		}
		err = errors.Join(err, freeErr)
	}
	return err
}
