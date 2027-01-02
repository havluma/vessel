//go:build !windows

package runner

// killTreeOnExit is a no-op off Windows.
func killTreeOnExit() error { return nil }

// endWithMe is a no-op off Windows.
func endWithMe(int) error { return nil }
