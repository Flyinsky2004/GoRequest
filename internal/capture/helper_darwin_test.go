//go:build darwin

package capture

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"golang.org/x/sys/unix"
)

func TestGR55SMStatusAndActions(t *testing.T) {
	for _, tc := range []struct {
		raw  int64
		want HelperState
		err  error
	}{
		{0, HelperNotRegistered, nil}, {1, HelperEnabled, nil},
		{2, HelperNeedsApproval, nil}, {3, HelperMissing, nil},
		{-1, HelperUnavailable, ErrService}, {1<<32 + 1, HelperUnavailable, ErrService},
	} {
		state, err := gr55SMStatus(tc.raw)
		if state != tc.want || err != tc.err {
			t.Fatalf("status %d: %q %v", tc.raw, state, err)
		}
	}
	for _, state := range []HelperState{HelperUnavailable, HelperMissing, HelperUntrusted, HelperMisplaced,
		HelperNotRegistered, HelperNeedsApproval, HelperEnabled, HelperLegacy, HelperUnsupported, "unknown"} {
		for _, action := range []HelperAction{HelperInspect, HelperInstall, HelperOpenSettings, "unknown"} {
			want := action == HelperInstall && state == HelperNotRegistered ||
				action == HelperOpenSettings && state == HelperNeedsApproval
			act, err := gr55SMShouldAct(action, state)
			idempotent := action == HelperInstall && (state == HelperNeedsApproval || state == HelperEnabled)
			if act != want || (err == nil) != (want || action == HelperInspect || idempotent) {
				t.Errorf("%s/%s: act=%t err=%v", action, state, act, err)
			}
		}
	}
	for _, state := range []HelperState{HelperLegacy, HelperMisplaced, HelperMissing, HelperUntrusted} {
		if got, err := gr55SMBlocked(HelperInspect, state); got != state || err != nil {
			t.Errorf("inspect %s: %q %v", state, got, err)
		}
		want := ErrComponent
		if state == HelperLegacy {
			want = ErrDeviceUnavailable
		}
		if got, err := gr55SMBlocked(HelperInstall, state); got != state || err != want {
			t.Errorf("blocked %s: %q %v", state, got, err)
		}
	}
}

func TestGR55SMRegistrationRefresh(t *testing.T) {
	for _, tc := range []struct {
		raw  int64
		ok   bool
		code int64
		want HelperState
		err  error
	}{
		{0, true, 0, HelperNotRegistered, ErrService},
		{1, true, 0, HelperEnabled, nil},
		{2, true, 0, HelperNeedsApproval, nil},
		{3, true, 0, HelperMissing, ErrService},
		{42, true, 0, HelperUnavailable, ErrService},
		{1, false, 12, HelperEnabled, ErrService},
		{2, false, 11, HelperNeedsApproval, ErrPermission},
		{0, false, 3, HelperUntrusted, ErrComponent},
		{0, false, 8, HelperMissing, ErrComponent},
		{0, false, 0, HelperNotRegistered, ErrService},
	} {
		if state, err := gr55SMRegistered(tc.raw, tc.ok, tc.code); state != tc.want || err != tc.err {
			t.Errorf("%+v: got %q %v", tc, state, err)
		}
	}
}

func TestGR55SMCanceled(t *testing.T) {
	if platformManageHelper == nil {
		t.Fatal("missing Darwin helper owner")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if state, err := gr55SMRequest(ctx, HelperInstall); state != HelperUnavailable || err != context.Canceled {
		t.Fatal("canceled work must stop before probing")
	}
	gr55SMGate <- struct{}{}
	defer func() { <-gr55SMGate }()
	if state, err := gr55SMManage(ctx, HelperOpenSettings); state != HelperUnavailable || err != context.Canceled {
		t.Fatal("canceled caller waited for native operation")
	}
	expired, stop := context.WithTimeout(t.Context(), -time.Second)
	defer stop()
	if state, err := gr55SMManage(expired, HelperInstall); state != HelperUnavailable || err != context.DeadlineExceeded {
		t.Fatal("expired caller waited for native operation")
	}
}

func TestGR55SMTrustInputs(t *testing.T) {
	const root = "/Applications/My Apps/GoRequest.app"
	const exe = root + "/Contents/MacOS/GoRequest"
	if !gr55SMLocation(root, exe) || !gr55SMTeamID("ABC0123456") {
		t.Fatal("valid inputs refused")
	}
	for _, dir := range []string{"/ApplicationsFake/A.app", "/Applications/../tmp/A.app",
		"/Applications//A.app", "/Applications/A", "Applications/A.app", "/Volumes/A.app"} {
		if gr55SMLocation(dir, dir+"/Contents/MacOS/app") {
			t.Errorf("accepted %q", dir)
		}
	}
	for _, path := range []string{exe + "/../GoRequest", root + "/Contents/Resources/GoRequest", "/Applications/B.app/Contents/MacOS/app"} {
		if gr55SMLocation(root, path) {
			t.Errorf("accepted executable %q", path)
		}
	}
	for _, team := range []string{"", "ABCDEFGHIJK", "ABC012345", "abc0123456", "ABC\x00012345", "A\" or true"} {
		if gr55SMTeamID(team) {
			t.Errorf("accepted %q", team)
		}
	}
	for _, mode := range []uint16{unix.S_IFLNK | 0755, unix.S_IFDIR | 0755, unix.S_IFIFO | 0755,
		unix.S_IFREG | 04755, unix.S_IFREG | 0777, unix.S_IFREG | 0644} {
		if gr55SMSafeFile(unix.Stat_t{Mode: mode, Nlink: 1, Size: 1}, true) {
			t.Errorf("accepted mode %o", mode)
		}
	}
	st := unix.Stat_t{Mode: unix.S_IFREG | 0755, Nlink: 1, Size: 1}
	if !gr55SMSafeFile(st, true) {
		t.Fatal("executable refused")
	}
	st.Nlink++
	if gr55SMSafeFile(st, true) {
		t.Fatal("accepted hard link")
	}
}

// Only Foundation objects in memory. Never construct a service, register a
// daemon, touch the filesystem, or open System Settings.
func TestGR55SMFoundationInputs(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	lib, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(lib)
	pool := gr55SMClass("NSAutoreleasePool").Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	api := gr55SMAPI{domains: []objc.ID{gr55SMString("expected")}}
	for name, want := range map[string]int64{"expected": 3, "other": 0} {
		failure := gr55SMClass("NSError").Send(objc.RegisterName("errorWithDomain:code:userInfo:"), gr55SMString(name), 3, 0)
		if api.errorCode(failure) != want {
			t.Errorf("incorrect domain handling for %s", name)
		}
	}

	const plist = `<plist version="1.0"><dict>
<key>Label</key><string>local.gorequest.desktop.tun-mac</string>
<key>BundleProgram</key><string>Contents/Resources/gorequest-tun-mac</string>
<key>ProgramArguments</key><array><string>gorequest-tun-mac</string><string>--daemon</string></array>
<key>Sockets</key><dict><key>Listener</key><dict>
<key>SockPathName</key><string>/var/run/local.gorequest.desktop.tun-mac.sock</string>
<key>SockType</key><string>stream</string>
<key>SockPathMode</key><integer>438</integer>
</dict></dict></dict></plist>`
	valid := func(s string) bool {
		data := gr55SMClass("NSData").Send(objc.RegisterName("dataWithBytes:length:"), []byte(s), len(s))
		return gr55SMValidPlist(data)
	}
	explicit := strings.Replace(plist, "<key>SockType", "<key>SockFamily</key><string>Unix</string><key>SockPassive</key><true/><key>SockType", 1)
	if !valid(plist) || !valid(explicit) || !valid(strings.Replace(plist, "<key>SockType</key><string>stream</string>", "", 1)) {
		t.Fatal("valid daemon plist rejected")
	}
	if valid(strings.Replace(explicit, "Unix", "IPv4", 1)) || valid(strings.Replace(explicit, "<true/>", "<false/>", 1)) {
		t.Fatal("accepted non-Unix or non-listening socket")
	}
	for old, replacement := range map[string]string{
		"Contents/Resources/": "../", "--daemon": "--other", "Listener": "Other",
		"stream": "dgram", "/var/run/": "/tmp/", "438": "511",
		"<integer>438</integer>": "<real>438.0</real>",
		"<key>Label":             "<key>Program</key><string>/other</string><key>Label",
		"<key>BundleProgram":     "<key>KeepAlive</key><true/><key>BundleProgram",
		"<key>Sockets":           "<key>RunAtLoad</key><true/><key>Sockets",
		"<array>":                "<array><string>extra</string>",
	} {
		if valid(strings.Replace(plist, old, replacement, 1)) {
			t.Errorf("accepted changed %q", old)
		}
	}
}
