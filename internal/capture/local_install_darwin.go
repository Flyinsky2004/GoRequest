package capture

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"gorequest/internal/maclocal"
)

// Use the system Installer for local builds. The GUI never runs a privileged
// command or handles credentials. No paths or launch arguments from the project,
// the application bundle's plist, or the environment enter the service job.
const localLaunchPlist = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>` + maclocal.Label + `</string>
<key>ProgramArguments</key><array><string>` + maclocal.Executable + `</string><string>--daemon</string></array>
<key>Sockets</key><dict><key>Listener</key><dict>
<key>SockType</key><string>stream</string>
<key>SockPathName</key><string>` + maclocal.Socket + `</string>
<key>SockPathMode</key><integer>438</integer>
</dict></dict>
</dict></plist>
`

// Only the local job is replaced. Do not change a disabled service's user
// approval, or touch the separate SMAppService registration.
const localPayloadPlist = maclocal.Directory + "/" + maclocal.Label + ".plist"

const localPreinstall = `#!/bin/sh
set -eu
[ "$3" = / ] || exit 1
for dir in /Library /Library/LaunchDaemons /Library/PrivilegedHelperTools ` + maclocal.Directory + `; do
  [ ! -L "$dir" ] || exit 1
  if [ -e "$dir" ]; then
    [ -d "$dir" ] && [ "$(/usr/bin/stat -f %u "$dir")" = 0 ] || exit 1
    mode=$(/usr/bin/stat -f %Lp "$dir") || exit 1
    [ "$((0$mode & 022))" -eq 0 ] || exit 1
  fi
done
for file in ` + localPayloadPlist + ` ` + maclocal.Plist + ` ` + maclocal.Receipt + ` ` + maclocal.Executable + `; do
  [ ! -L "$file" ] || exit 1
  if [ -e "$file" ]; then
    [ -f "$file" ] && [ "$(/usr/bin/stat -f %u:%l "$file")" = 0:1 ] || exit 1
  fi
done
`
const localPostinstall = `#!/bin/sh
set -eu
[ "$3" = / ] || exit 1
/usr/bin/install -S -o root -g wheel -m 0644 ` + localPayloadPlist + ` ` + maclocal.Plist + `
if /bin/launchctl print system/` + maclocal.Label + ` >/dev/null 2>&1; then
  /bin/launchctl bootout system/` + maclocal.Label + `
fi
/bin/launchctl bootstrap system ` + maclocal.Plist + `
`

func buildLocalPackage(ctx context.Context, dir, source string, p maclocal.Pair) (string, error) {
	if !p.Valid() {
		return "", ErrComponent
	}
	root := filepath.Join(dir, "payload")
	scripts := filepath.Join(dir, "scripts")
	for _, name := range []string{scripts, root} {
		if err := os.Mkdir(name, 0755); err != nil {
			return "", err
		}
	}
	for _, f := range []struct {
		path, data string
		mode       os.FileMode
	}{
		{filepath.Join(root, filepath.Base(maclocal.Receipt)), p.String(), 0644},
		{filepath.Join(root, filepath.Base(localPayloadPlist)), localLaunchPlist, 0644},
		{filepath.Join(scripts, "preinstall"), localPreinstall, 0755},
		{filepath.Join(scripts, "postinstall"), localPostinstall, 0755},
	} {
		if err := os.WriteFile(f.path, []byte(f.data), f.mode); err != nil {
			return "", err
		}
		if err := os.Chmod(f.path, f.mode); err != nil {
			return "", err
		}
	}
	fd, err := unix.Open(source, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW_ANY|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	src := os.NewFile(uintptr(fd), source)
	defer src.Close()
	const maxSize = 128 << 20
	info, err := src.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSize {
		return "", ErrComponent
	}
	dest := filepath.Join(root, filepath.Base(maclocal.Executable))
	dst, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return "", err
	}
	n, copyErr := io.Copy(dst, io.LimitReader(src, maxSize+1))
	if dst.Close() != nil || copyErr != nil || n != info.Size() || os.Chmod(dest, 0755) != nil || !p.CheckHelper(ctx, dest) {
		return "", ErrComponent
	}
	pkg := filepath.Join(dir, "GoRequest-TUN-Helper.pkg")
	cmd := macCommand(ctx, "/usr/bin/pkgbuild", "--root", root, "--identifier", maclocal.Label, "--install-location", maclocal.Directory, "--ownership", "recommended", "--version", "1.0", "--scripts", scripts, pkg)
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return pkg, nil
}

var localInstallActive atomic.Bool

func openLocalInstaller(ctx context.Context, source string, p maclocal.Pair) error {
	if !localInstallActive.CompareAndSwap(false, true) {
		return ErrService
	}
	dir, err := os.MkdirTemp("/private/tmp", "GoRequest-Helper-")
	if err != nil {
		localInstallActive.Store(false)
		return ErrService
	}
	cleanup := func() {
		_ = os.RemoveAll(dir)
		localInstallActive.Store(false)
	}
	pkg, err := buildLocalPackage(ctx, dir, source, p)
	if err != nil || ctx.Err() != nil {
		cleanup()
		return ErrComponent
	}
	// Keep the private package around until this instance of Installer closes.
	// Do not interpret a LaunchServices handoff as approval.
	life, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	cmd := macCommand(life, "/usr/bin/open", "-W", "-n", "-a", "/System/Library/CoreServices/Installer.app", pkg)
	if cmd.Start() != nil {
		cancel()
		cleanup()
		return ErrService
	}
	done := make(chan error, 1)
	go func() {
		defer cancel()
		defer cleanup()
		done <- cmd.Wait()
	}()
	select {
	case e := <-done:
		if e != nil {
			return ErrService
		}
	case <-time.After(400 * time.Millisecond):
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func localHelper(ctx context.Context, action HelperAction, source string, p maclocal.Pair) (HelperState, error) {
	if installed, ok := maclocal.Installed(); ok && installed == p && p.CheckHelper(ctx, maclocal.Executable) {
		endpoint, err := macDaemonEndpoint(maclocal.Socket)
		if err != nil {
			return HelperUntrusted, err
		}
		if endpoint != nil {
			return HelperEnabled, nil
		}
		if !localInstallActive.Load() {
			if action == HelperOpenSettings {
				return HelperLocalInactive, gr55SMSettings(ctx)
			}
			if action != HelperInstall {
				return HelperLocalInactive, nil
			}
		}
	}
	if action == HelperOpenSettings {
		return HelperUnavailable, ErrPermission
	}
	if localInstallActive.Load() {
		return HelperLocalPending, nil
	}
	if action == HelperInstall {
		if err := openLocalInstaller(ctx, source, p); err != nil {
			return HelperLocalInstall, err
		}
		return HelperLocalPending, nil
	}
	return HelperLocalInstall, nil
}
