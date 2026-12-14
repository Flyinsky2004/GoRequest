//go:build !darwin && !windows

package capture

import (
	"context"
	"time"
)

// Passive interface capture is implemented by the platform helpers on Darwin
// and Windows only. Other systems report the device as unavailable; the UI
// still shows the mode and its prerequisites, never a silent downgrade.
func openPassiveSource(ctx context.Context, index int, emit func([]byte, time.Time)) (Service, error) {
	_ = ctx
	_ = index
	_ = emit
	return nil, ErrDeviceUnavailable
}
