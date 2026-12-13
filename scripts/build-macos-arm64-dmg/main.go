package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func main() {
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(os.Stderr, "macOS is required to build the darwin/arm64 DMG")
		os.Exit(1)
	}
	script := filepath.Join("scripts", "build-macos-arm64-dmg.sh")
	args := append([]string{script}, os.Args[1:]...)
	cmd := exec.Command("/bin/bash", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "failed to run %s: %v\n", script, err)
		os.Exit(1)
	}
}
