//go:build !darwin || !cgo

package store

// No verified lock status is available without macOS Security.framework.
func DefaultKeychainLocked() *bool { return nil }
