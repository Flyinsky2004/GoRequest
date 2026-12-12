//go:build darwin

package main

import (
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestDaemonTarget(t *testing.T) {
	nonce := [16]byte([]byte("0123456789abcdef"))
	request := [24]byte([]byte("GRM1\xc0\x00\x02\x01" + "0123456789abcdef"))
	if ip, code := daemonTarget(request, nonce); ip != [4]byte{192, 0, 2, 1} || code != 0 {
		t.Fatal("valid challenge rejected")
	}
	for _, tc := range []struct{ offset, value, code int }{
		{3, '2', incompatible}, {4, 127, conflict}, {4, 224, conflict}, {23, '0', incompatible},
	} {
		bad := request
		bad[tc.offset] = byte(tc.value)
		if ip, code := daemonTarget(bad, nonce); ip != [4]byte{} || code != tc.code {
			t.Fatalf("invalid frame at %d returned %v, %d", tc.offset, ip, code)
		}
	}

	grm2 := append([]byte{'G', 'R', 'M', '2', flagBypassSystemDNS, 198, 51, 100, 9}, nonce[:]...)
	treq, code := daemonTunnelRequest(grm2, nonce)
	if code != 0 || !treq.allPublic || !treq.bypassSystemDNS || treq.upstream != ([4]byte{198, 51, 100, 9}) {
		t.Fatalf("valid GRM2 daemon request rejected: %+v code=%d", treq, code)
	}
	badNonce := append([]byte(nil), grm2...)
	badNonce[len(badNonce)-1] ^= 0xff
	if _, code := daemonTunnelRequest(badNonce, nonce); code != incompatible {
		t.Fatalf("bad GRM2 nonce accepted: code=%d", code)
	}
}

func TestDaemonRequestFraming(t *testing.T) {
	for _, tc := range []struct {
		name              string
		size              int
		eof, rights, want bool
	}{
		{"exact", 24, true, false, true},
		{"short", 23, true, false, false},
		{"long", 25, true, false, false},
		{"second", 48, true, false, false},
		{"incomplete", 24, false, false, false},
		{"rights", 24, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(pair[0])
			defer unix.Close(pair[1])
			if !prepareControl(pair[0]) || validListener(pair[0]) {
				t.Fatal("expected a non-listening control socket")
			}
			var oob []byte
			if tc.rights {
				oob = unix.UnixRights(pair[0], pair[1])
			}
			if n, err := unix.SendmsgN(pair[1], make([]byte, tc.size), oob, nil, 0); err != nil || n != tc.size {
				t.Fatalf("queue frame: %d %v", n, err)
			}
			if tc.eof && unix.Shutdown(pair[1], unix.SHUT_WR) != nil {
				t.Fatal("shutdown")
			}
			var frame [24]byte
			var until time.Time
			if tc.eof {
				until = time.Now().Add(time.Second)
			}
			if got := readRequest(until, pair[0], frame[:]); got != tc.want {
				t.Fatalf("accepted = %v", got)
			}
		})
	}
}

func TestDaemonPeerPolicy(t *testing.T) {
	const desktop = "/Applications/App Name.app/Contents/MacOS/app"
	const helper = "/Applications/App Name.app/Contents/Resources/gorequest-tun-mac"
	if !sameApp(desktop, helper) {
		t.Fatal("valid bundle rejected")
	}
	for _, bad := range []string{
		"/Applications/Other.app/Contents/MacOS/app",
		"/Applications/App Name.app/Contents/MacOS/../MacOS/app",
		"/Applications/App Name.app/Contents/Resources/app",
		"/Applications-other/App Name.app/Contents/MacOS/app",
	} {
		if sameApp(bad, helper) {
			t.Fatal("accepted unrelated desktop")
		}
	}
	if sameApp(desktop, helper+".old") || sameApp("/tmp/App.app/Contents/MacOS/app", "/tmp/App.app/Contents/Resources/gorequest-tun-mac") {
		t.Fatal("accepted unrelated helper")
	}
	const user = 501
	var p unix.KinfoProc
	p.Eproc.Ucred.Uid, p.Eproc.Pcred.P_ruid, p.Eproc.Pcred.P_svuid = user, user, user
	if !consoleCaller(user, &p, user) || consoleCaller(user, &p, 502) ||
		consoleCaller(502, &p, 502) || consoleCaller(0, &unix.KinfoProc{}, 0) {
		t.Fatal("console ownership policy")
	}
	p.Eproc.Pcred.P_svuid = 0
	if consoleCaller(user, &p, user) {
		t.Fatal("accepted saved root identity")
	}
}

func TestLaunchSocketName(t *testing.T) {
	const staging = "/var/run/com.apple.launchd.Test0123Ab/Listener"
	for _, name := range []string{daemonSocket, staging} {
		if !launchSocketName(name, daemonSocket) {
			t.Fatalf("rejected launchd listener %q", name)
		}
	}
	for _, name := range []string{
		"", "/var/run/local.gorequest.desktop.tun-mac.local.sock",
		"/var/run/com.apple.launchd./Listener",
		"/var/run/com.apple.launchd.x/../Listener",
		"/tmp/com.apple.launchd.Test0123Ab/Listener",
		staging + ".backup", staging + "/Listener",
	} {
		if launchSocketName(name, daemonSocket) {
			t.Fatalf("accepted unexpected name %q", name)
		}
	}
}
