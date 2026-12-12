//go:build windows

// The helper accepts no command line, paths, commands or inherited handles.
package main

import (
	"os"

	"gorequest/internal/capture"
)

func main() {
	if len(os.Args) != 1 {
		os.Exit(1)
	}
	os.Exit(capture.RunWindowsTUNHelper())
}
