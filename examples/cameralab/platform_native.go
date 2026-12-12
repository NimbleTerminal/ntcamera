//go:build !js

package main

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"errors"
	"image"
	"io"
	"os"
	"runtime"

	"nimbleterminal.dev/ntcamera"
	"nimbleterminal.dev/ntmediabox"
)

const nativeTerminal = true

// nativeMode is the mode Camera Lab captures in, 640×480 from device or
// the default camera, and the box its frames are fitted into.
func nativeMode(ctx context.Context, device string) (ntcamera.Mode, image.Point, error) {
	format, defaultDevice := "YUYV", "video0"
	if runtime.GOOS == "darwin" {
		format, defaultDevice = "BGRA", "default"
	}
	if device == "" {
		device = defaultDevice
	}
	mode := ntcamera.Mode{Device: device, Format: format, Width: 640, Height: 480}
	box := image.Pt(640, 480)
	if runtime.GOOS == "linux" {
		ranges, err := ntcamera.ListModes(ctx, ntcamera.WorkerConfig{}, device)
		if err != nil {
			return ntcamera.Mode{}, image.Point{}, err
		}
		// Drivers may support exact S_FMT requests without reporting sizes.
		// Keep the original explicit mode as a fallback for those drivers.
		if chosen, ok := ntcamera.ChooseMode(device, ranges, box); ok {
			mode = chosen
		}
	}
	return mode, box, nil
}

func capture(ctx context.Context, device string, frame func(*image.RGBA)) error {
	mode, box, err := nativeMode(ctx, device)
	if err != nil {
		return err
	}
	failed := make(chan error, 1)
	c, err := ntcamera.StartSession(ntcamera.WorkerConfig{}, mode, box, func(s ntmediabox.Status) {
		if s.State == ntmediabox.Failed {
			select {
			case failed <- ntcamera.StatusError(s):
			default:
			}
		}
	}, func(f ntmediabox.Frame) { frame(f.Image) })
	if err != nil {
		return err
	}
	defer c.Close()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.Dead():
		if err := c.Err(); err != nil {
			return err
		}
		return io.EOF
	case err := <-failed:
		return err
	}
}
func cameraMessage(err error) string {
	if errors.Is(err, ntcamera.ErrUnsupported) {
		return "Native camera capture is unavailable in this build"
	}
	if errors.Is(err, ntcamera.ErrPermissionDenied) {
		if runtime.GOOS == "darwin" {
			return "Camera access denied. Check Camera in Privacy & Security settings."
		}
		return "Camera access denied. Check device ACL."
	}
	if errors.Is(err, ntcamera.ErrDeviceUnavailable) {
		return "Camera unavailable. Check that it is connected."
	}
	return err.Error()
}
func presentCanvas(*image.NRGBA, string) {}
func clearCanvas()                       {}
func showError(err error)                { os.Stderr.WriteString(err.Error() + "\n") }

func bindPicker(func(tea.Msg)) func()     { return func() {} }
func updatePicker(bool, float64, float64) {}
