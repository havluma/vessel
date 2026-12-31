//go:build !windows

package runner

import (
	"context"
	"time"
)

// watchDir is a look every second (or until ctx ends), where no notification is used yet.
func watchDir(string) (wait func(ctx context.Context, max time.Duration) error, done func(), err error) {
	wait = func(ctx context.Context, _ time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
			return nil
		}
	}
	return wait, func() {}, nil
}
