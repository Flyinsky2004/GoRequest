// Package maclocal binds a locally installed TUN service to the exact ad-hoc
// binaries approved in Installer. A code hash is not a publisher identity.
package maclocal

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	DesktopID  = "local.gorequest.desktop"
	HelperID   = DesktopID + ".tun-mac"
	Label      = HelperID + ".local"
	Directory  = "/Library/PrivilegedHelperTools/" + Label
	Executable = Directory + "/gorequest-tun-mac"
	Receipt    = Directory + "/pair"
	Plist      = "/Library/LaunchDaemons/" + Label + ".plist"
	Socket     = "/var/run/" + Label + ".sock"
)

type Pair struct {
	UID             uint32
	Desktop, Helper string
}

func validHash(hash string) bool {
	if len(hash) != 40 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func (p Pair) Valid() bool {
	return p.UID != 0 && validHash(p.Desktop) && validHash(p.Helper) && p.Desktop != p.Helper
}

func (p Pair) String() string {
	return fmt.Sprintf("GR1 %d %s %s\n", p.UID, p.Desktop, p.Helper)
}

func parseReceipt(b []byte) (Pair, bool) {
	var p Pair
	_, err := fmt.Sscanf(string(b), "GR1 %d %s %s", &p.UID, &p.Desktop, &p.Helper)
	return p, err == nil && p.Valid() && string(b) == p.String()
}

// Require the system-owned copy. Never read policy from the client or app.
func Installed() (Pair, bool) {
	for _, name := range []string{"/Library", filepath.Dir(Plist), filepath.Dir(Directory), Directory, Executable, Plist, Receipt} {
		var st unix.Stat_t
		if unix.Lstat(name, &st) != nil || st.Uid != 0 || st.Mode&06022 != 0 {
			return Pair{}, false
		}
		if name == Executable && st.Mode&0111 != 0111 {
			return Pair{}, false
		}
		switch name {
		case Receipt, Executable, Plist:
			if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size <= 0 {
				return Pair{}, false
			}
		default:
			if st.Mode&unix.S_IFMT != unix.S_IFDIR {
				return Pair{}, false
			}
		}
		if os.Geteuid() != 0 {
			if err := unix.Access(name, unix.W_OK); err != unix.EACCES && err != unix.EROFS {
				return Pair{}, false
			}
		}
	}
	fd, err := unix.Open(Receipt, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW_ANY|unix.O_NONBLOCK, 0)
	if err != nil {
		return Pair{}, false
	}
	f := os.NewFile(uintptr(fd), Receipt)
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 128))
	if err != nil {
		return Pair{}, false
	}
	return parseReceipt(b)
}

func codesign(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/bin/codesign", args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd
}

func adHocHash(info string, id string) string {
	var hash string
	var hardened bool
	fields := map[string]bool{}
	for line := range strings.SplitSeq(info, "\n") {
		if strings.HasPrefix(line, "Authority=") || (strings.HasPrefix(line, "TeamIdentifier=") && line != "TeamIdentifier=not set") {
			return ""
		}
		if strings.HasPrefix(line, "CodeDirectory ") {
			hardened = strings.Contains(line, " flags=0x10002(adhoc,runtime) ")
		}
		fields[line] = true
		if h, ok := strings.CutPrefix(line, "CDHash="); ok {
			if hash != "" {
				return ""
			}
			hash = h
		}
	}
	if !fields["Signature=adhoc"] || !fields["TeamIdentifier=not set"] || !fields["Identifier="+id] ||
		!fields["CandidateCDHash sha256="+hash] || !validHash(hash) || !hardened {
		return ""
	}
	return hash
}

// Identify only the hardened, resource-sealed local build. A failed Apple
// signature check must never cause a team-signed build to enter this path.
func Identify(ctx context.Context, app, helper string) (Pair, bool) {
	read := func(path, id string) string {
		if !validPath(path) {
			return ""
		}
		b, err := codesign(ctx, "--display", "--verbose=4", path).CombinedOutput()
		if err != nil {
			return ""
		}
		return adHocHash(string(b), id)
	}
	p := Pair{uint32(os.Getuid()), read(app, DesktopID), read(helper, HelperID)}
	return p, p.Valid() && p.Verify(ctx, os.Getpid(), app, 0, helper)
}

func validPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && !strings.ContainsAny(path, "\r\n")
}

func check(ctx context.Context, id, hash, path string, pid int) bool {
	if !validHash(hash) || pid < 0 || !validPath(path) {
		return false
	}
	req := fmt.Sprintf("=identifier %q and cdhash H%q", id, hash)
	args := []string{"--verify", "--strict", "-R", req, path}
	if pid > 0 {
		args = append(args, strconv.Itoa(pid))
	}
	return codesign(ctx, args...).Run() == nil
}

func (p Pair) Verify(ctx context.Context, desktopPID int, app string, helperPID int, helper string) bool {
	return p.Valid() && desktopPID > 1 && check(ctx, DesktopID, p.Desktop, app, desktopPID) && check(ctx, HelperID, p.Helper, helper, helperPID)
}

func (p Pair) CheckHelper(ctx context.Context, path string) bool {
	return p.Valid() && check(ctx, HelperID, p.Helper, path, 0)
}
