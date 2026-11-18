//go:build !linux || android || (!amd64 && !arm64)

package ntcamera

import "nimbleterminal.dev/ntmediabox"

func startHelper(WorkerConfig, string, func(ntmediabox.Status), func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	return nil, ErrUnsupported
}

// ServeWorker reports ErrUnsupported on platforms without a native backend.
func ServeWorker(string) error { return ErrUnsupported }
