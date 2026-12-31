//go:build !windows

package runner

// killTreeOnExit is a no-op off Windows.
func killTreeOnExit() error { return nil }
