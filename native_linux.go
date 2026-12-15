//go:build linux && !android && (amd64 || arm64)

package ntcamera

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"nimbleterminal.dev/ntcamera/internal/v4l2"
	"nimbleterminal.dev/ntmediabox"
)

// The worker runs in another process and samples every frame; the host
// drops those over a rate cap as they arrive.
func startHelper(cfg WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	device := mode.Device
	if !validDevice(device) || (mode.Format != "YUYV" && mode.Format != "UYVY") {
		return nil, errors.New("ntcamera: Linux capture requires videoN and YUYV or UYVY")
	}
	cfgHelper, file, err := cameraHelperConfig(cfg, device)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	client, _, err := ntmediabox.StartMediaHelperWithOptions(cfgHelper, opts.clientOptions(onStatus, opts.hostPaced(onFrame), nil))
	return client, err
}

func cameraHelperConfig(cfg WorkerConfig, device string) (ntmediabox.HelperConfig, *os.File, error) {
	var config ntmediabox.HelperConfig
	if !validDevice(device) {
		return config, nil, errors.New("ntcamera: expected a bare videoN device name")
	}
	var worker string
	var err error
	if cfg.WorkerPath == "" {
		worker, err = ntmediabox.ResolveSibling("ntcamera-worker")
	} else {
		worker, err = ntmediabox.VerifyBinary(cfg.WorkerPath)
	}
	if err != nil {
		return config, nil, err
	}

	path := "/dev/" + device
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return config, nil, openError(path, err)
	}
	file := os.NewFile(uintptr(fd), path)

	if err := checkVideoDevice(fd, path); err != nil {
		file.Close()
		return config, nil, err
	}
	return ntmediabox.HelperConfig{
		Policy:     ntmediabox.Policy{ExecPaths: []string{worker}},
		WorkerPath: worker, WorkerArgs: []string{device}, StagePath: cfg.StagePath,
		ExtraFiles: []*os.File{file},
	}, file, nil
}

// openError names why the host could not open a camera. The path error stays
// in the chain, so os.ErrPermission and os.ErrNotExist still match.
func openError(path string, err error) error {
	failure := &os.PathError{Op: "open", Path: path, Err: err}
	switch {
	case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
		return fmt.Errorf("%w: %w", ErrPermissionDenied, failure)
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENODEV), errors.Is(err, unix.ENXIO):
		return fmt.Errorf("%w: %w", ErrDeviceUnavailable, failure)
	}
	return failure
}

// The kernel answers ENODEV once a camera is unplugged.
func captureError(err error) error {
	if errors.Is(err, unix.ENODEV) {
		return fmt.Errorf("%w: %w", ErrDeviceUnavailable, err)
	}
	return err
}

// linuxCamera reports a vanished device by name, so the host can tell an
// unplugged camera from a driver fault.
type linuxCamera struct{ *v4l2.Device }

func (c linuxCamera) Start(format string, width, height int) error {
	return captureError(c.Device.Start(format, width, height))
}

func (c linuxCamera) Frame(w, h int) ([]byte, int, int, error) {
	pix, fw, fh, err := c.Device.Frame(w, h)
	return pix, fw, fh, captureError(err)
}

func checkVideoDevice(fd int, name string) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFCHR || unix.Major(uint64(stat.Rdev)) != 81 {
		return fmt.Errorf("ntcamera: %s is not a video4linux character device", name)
	}
	return nil
}

// ServeWorker runs the dedicated helper on the descriptors from Start.
// device is a protocol identifier for fd 4, never a path opened by the worker.
func ServeWorker(device string) error {
	return serveDevice(device, false)
}

// ServeModeProbe writes the supported modes for the inherited device to the host.
func ServeModeProbe(device string) error { return serveDevice(device, true) }

// ServePermissionProbe reports ErrUnsupported: Linux has no permission
// step apart from opening the device.
func ServePermissionProbe(bool) error { return ErrUnsupported }

func serveDevice(device string, probe bool) error {
	if !validDevice(device) {
		return errors.New("ntcamera: invalid worker device name")
	}
	const (
		connFD   = 3
		deviceFD = 4
	)
	var stat unix.Stat_t
	if err := unix.Fstat(connFD, &stat); err != nil {
		return err
	}
	if kind := stat.Mode & unix.S_IFMT; kind != unix.S_IFSOCK && kind != unix.S_IFIFO {
		return errors.New("ntcamera: fd 3 is not a helper connection")
	}
	if err := checkVideoDevice(deviceFD, "fd 4"); err != nil {
		return err
	}
	defer unix.Close(deviceFD)
	// Reassert nonblocking after os/exec has passed the descriptor.
	if err := unix.SetNonblock(deviceFD, true); err != nil {
		return err
	}
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	cam := v4l2.New(deviceFD)
	if probe {
		return writeModes(conn, cam)
	}
	return serve(conn, device, linuxCamera{cam})
}
