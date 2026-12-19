//go:build !darwin && !linux

package providers

import (
	"context"
	"time"
)

func runAgyCLI(context.Context, string, func() time.Time) (Data, error) {
	return nil, fail("agy_pty_unsupported", false)
}
