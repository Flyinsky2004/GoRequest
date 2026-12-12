//go:build darwin

package capture

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ebitengine/purego/objc"
	"golang.org/x/sys/unix"
)

const (
	gr55SMDesktop  = "local.gorequest.desktop"
	gr55SMLabel    = gr55SMDesktop + ".tun-mac"
	gr55SMPlist    = gr55SMLabel + ".plist"
	gr55SMResource = "Library/LaunchDaemons/" + gr55SMPlist
	gr55SMHelper   = "gorequest-tun-mac"
	gr55SMProgram  = "Contents/Resources/" + gr55SMHelper
	gr55SMSocket   = "/var/run/" + gr55SMLabel + ".sock"
)

func gr55SMLocation(root, exe string) bool {
	return strings.HasPrefix(root, "/Applications/") && strings.HasSuffix(root, ".app") &&
		filepath.Clean(root) == root && filepath.Clean(exe) == exe &&
		filepath.Dir(exe) == root+"/Contents/MacOS"
}

type gr55SMFiles struct {
	files [4]unix.Stat_t
	plist string
}

func gr55SMSnapshot(root, exe string) (gr55SMFiles, HelperState) {
	var snapshot gr55SMFiles
	paths := [...]string{exe, root + "/" + gr55SMProgram, root + "/Contents/Info.plist", root + "/Contents/" + gr55SMResource}
	for i, path := range paths {
		// Darwin's O_NOFOLLOW_ANY rejects links in *any* path component.
		// O_NONBLOCK avoids hanging on a substituted FIFO before fstat.
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW_ANY|unix.O_NONBLOCK, 0)
		if err == unix.ENOENT || err == unix.ENOTDIR {
			return gr55SMFiles{}, HelperMissing
		}
		if err != nil {
			return gr55SMFiles{}, HelperUntrusted
		}
		file := os.NewFile(uintptr(fd), path)
		defer file.Close()
		st := &snapshot.files[i]
		if unix.Fstat(fd, st) != nil || !gr55SMSafeFile(*st, i < 2) {
			return gr55SMFiles{}, HelperUntrusted
		}
		// Reads may change access time even when the signed files are unchanged.
		st.Atim = unix.Timespec{}
		if i == len(paths)-1 {
			const limit = 64 << 10
			if st.Size > limit {
				return gr55SMFiles{}, HelperUntrusted
			}
			data, err := io.ReadAll(io.LimitReader(file, limit+1))
			if err != nil || int64(len(data)) != st.Size {
				return gr55SMFiles{}, HelperUntrusted
			}
			snapshot.plist = string(data)
		}
	}
	return snapshot, ""
}

func gr55SMSafeFile(st unix.Stat_t, executable bool) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Mode&06002 == 0 &&
		st.Nlink == 1 && st.Size > 0 && (!executable || st.Mode&0111 != 0)
}

// Validate the sealed bytes using Foundation's property list parser. Do not
// follow Program, BundleProgram or any other path supplied by the document.
func gr55SMValidPlist(data objc.ID) bool {
	root := gr55SMClass("NSPropertyListSerialization").Send(
		objc.RegisterName("propertyListWithData:options:format:error:"), data, 0, 0, 0)
	kind := func(obj objc.ID, name string) bool {
		return objc.Send[bool](obj, objc.RegisterName("isKindOfClass:"), gr55SMClass(name))
	}
	get := func(dict objc.ID, key string) objc.ID {
		return dict.Send(objc.RegisterName("objectForKey:"), gr55SMString(key))
	}
	count := objc.RegisterName("count")
	if !kind(root, "NSDictionary") || !gr55SMEqual(get(root, "Label"), gr55SMLabel) ||
		!gr55SMEqual(get(root, "BundleProgram"), gr55SMProgram) {
		return false
	}
	args := get(root, "ProgramArguments")
	at := objc.RegisterName("objectAtIndex:")
	if !kind(args, "NSArray") || args.Send(count) != 2 ||
		!gr55SMEqual(args.Send(at, 0), gr55SMHelper) || !gr55SMEqual(args.Send(at, 1), "--daemon") {
		return false
	}
	keys := objc.ID(4)
	for _, name := range []string{"RunAtLoad", "KeepAlive"} {
		if value := get(root, name); value != 0 {
			if value != gr55SMClass("NSNumber").Send(objc.RegisterName("numberWithBool:"), false) {
				return false
			}
			keys++
		}
	}
	sockets := get(root, "Sockets")
	if root.Send(count) != keys || !kind(sockets, "NSDictionary") || sockets.Send(count) != 1 {
		return false
	}
	listener := get(sockets, "Listener")
	if !kind(listener, "NSDictionary") || !gr55SMEqual(get(listener, "SockPathName"), gr55SMSocket) {
		return false
	}
	mode := get(listener, "SockPathMode")
	if !kind(mode, "NSNumber") {
		return false
	}
	// NSNumber equality alone also accepts a plist real such as 438.0.
	switch objc.Send[string](mode, objc.RegisterName("objCType")) {
	case "s", "S", "i", "I", "l", "L", "q", "Q":
	default:
		return false
	}
	if mode.Send(objc.RegisterName("unsignedLongLongValue")) != 438 {
		return false
	}
	// SockPathName implies Unix. Accept explicit defaults as well as omission.
	keys = 2
	for key, want := range map[string]string{"SockType": "stream", "SockFamily": "Unix"} {
		if value := get(listener, key); value != 0 {
			if !gr55SMEqual(value, want) {
				return false
			}
			keys++
		}
	}
	if passive := get(listener, "SockPassive"); passive != 0 {
		if passive != gr55SMClass("NSNumber").Send(objc.RegisterName("numberWithBool:"), true) {
			return false
		}
		keys++
	}
	return listener.Send(count) == keys
}
