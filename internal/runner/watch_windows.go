//go:build windows

package runner

import (
	"context"
	"time"

	"golang.org/x/sys/windows"
)

// watchDir hears files made, renamed or removed in dir (or below) by a notification of the
// system, no polling. wait returns after a change since the last wait (one that came before
// it is not lost), when ctx ends, or after max.
func watchDir(dir string) (wait func(ctx context.Context, max time.Duration) error, done func(), err error) {
	h, err := windows.FindFirstChangeNotification(dir, true, windows.FILE_NOTIFY_CHANGE_FILE_NAME)
	if err != nil {
		return nil, nil, err
	}
	wait = func(ctx context.Context, max time.Duration) error {
		for end := time.Now().Add(max); ctx.Err() == nil && time.Now().Before(end); {
			ev, err := windows.WaitForSingleObject(h, 1000) // a second at most, to hear ctx
			if err != nil {
				return err
			}
			if ev == windows.WAIT_OBJECT_0 {
				return windows.FindNextChangeNotification(h)
			}
		}
		return ctx.Err()
	}
	return wait, func() { _ = windows.FindCloseChangeNotification(h) }, nil
}
