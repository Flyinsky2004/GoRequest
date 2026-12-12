package capture

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gorequest/internal/maclocal"
)

func TestLocalInstallerJob(t *testing.T) {
	for _, script := range []string{localPreinstall, localPostinstall} {
		cmd := exec.Command("/bin/sh", "-n")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	plist := filepath.Join(t.TempDir(), "job.plist")
	if err := os.WriteFile(plist, []byte(localLaunchPlist), 0600); err != nil {
		t.Fatal(err)
	}
	for key, expected := range map[string]string{
		"Label":                         maclocal.Label,
		"ProgramArguments":              "2",
		"ProgramArguments.0":            maclocal.Executable,
		"ProgramArguments.1":            "--daemon",
		"Sockets.Listener.SockPathName": maclocal.Socket,
		"Sockets.Listener.SockPathMode": "438",
	} {
		out, err := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-n", plist).CombinedOutput()
		if err != nil || string(out) != expected {
			t.Errorf("%s: %s (%v)", key, out, err)
		}
	}
	if maclocal.Socket == macDaemonSocket || strings.Contains(localLaunchPlist, "KeepAlive") || strings.Contains(localLaunchPlist, "RunAtLoad") {
		t.Fatal("local job must be isolated and socket activated")
	}
}

func TestLocalInstallerRejectsInvalidHelper(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "helper")
	if err := os.WriteFile(src, []byte("not signed"), 0700); err != nil {
		t.Fatal(err)
	}
	p := maclocal.Pair{UID: 501, Desktop: strings.Repeat("ab", 20), Helper: strings.Repeat("cd", 20)}
	if pkg, err := buildLocalPackage(t.Context(), dir, src, p); !errors.Is(err, ErrComponent) || pkg != "" {
		t.Fatalf("unexpected result %q %v", pkg, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "GoRequest-TUN-Helper.pkg")); !os.IsNotExist(err) {
		t.Fatal("unexpected package")
	}
}
