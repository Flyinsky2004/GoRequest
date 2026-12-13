//go:build !windows

package main

import "os"

// privateTempDir creates a one-time directory readable only by this user.
func privateTempDir(prefix string) (string, error) {
	return os.MkdirTemp("", prefix)
}
