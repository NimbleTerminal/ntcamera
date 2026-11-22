//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios && ntcamera_macos)

package ntcamera

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"nimbleterminal.dev/ntmediabox"
)

type modeReply struct {
	Modes []ModeRange
	Error string
}

func readProbe(ctx context.Context, helper *ntmediabox.Helper, reply any) error {
	defer helper.Close()
	stop := context.AfterFunc(ctx, func() { helper.Close() })
	defer stop()
	const maxReply = 128 << 10
	data, err := io.ReadAll(io.LimitReader(helper.Conn, maxReply+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if len(data) > maxReply {
		return errors.New("ntcamera: oversized discovery response")
	}
	if err := json.Unmarshal(data, reply); err != nil {
		return fmt.Errorf("ntcamera: invalid discovery response from worker: %w", err)
	}
	return nil
}
