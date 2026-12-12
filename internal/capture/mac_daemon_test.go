//go:build darwin

package capture

import (
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMacDaemonEndpointPolicy(t *testing.T) {
	const dir = "/private/var/run"
	st := unix.Stat_t{Mode: unix.S_IFDIR | 0775, Gid: 1}
	if !macDaemonDirOK(dir, st) || macDaemonDirOK("/private", st) {
		t.Fatal("unexpected group-write exception")
	}
	st.Gid = 20
	if macDaemonDirOK(dir, st) {
		t.Fatal("accepted writable group")
	}
	st.Mode = unix.S_IFDIR | 0777
	if macDaemonDirOK(dir, st) {
		t.Fatal("accepted public directory")
	}
	st = unix.Stat_t{Mode: unix.S_IFSOCK | 0666, Nlink: 1}
	if !macDaemonSocketOK(st) {
		t.Fatal("launchd socket rejected")
	}
	for _, bad := range []unix.Stat_t{
		{Mode: unix.S_IFSOCK | 0666, Nlink: 1, Uid: 501},
		{Mode: unix.S_IFSOCK | 0666, Nlink: 2},
		{Mode: unix.S_IFSOCK | 0777, Nlink: 1},
		{Mode: unix.S_IFLNK | 0666, Nlink: 1},
		{Mode: unix.S_IFREG | 0666, Nlink: 1},
	} {
		if macDaemonSocketOK(bad) {
			t.Fatal("accepted unsafe endpoint")
		}
	}
}

func TestMacDaemonProtocol(t *testing.T) {
	if macDaemonTeam("Identifier=app\nTeamIdentifier=A012345678\n") != "A012345678" {
		t.Fatal("valid team rejected")
	}
	for _, value := range []string{"", "not set", "123456789\"", "01234567890", "a012345678"} {
		if macDaemonTeam("TeamIdentifier="+value) != "" {
			t.Fatal("invalid team accepted")
		}
	}
	req := macDaemonRequest([4]byte{192, 0, 2, 1}, [16]byte([]byte("0123456789abcdef")))
	if string(req[:]) != "GRM1\xc0\x00\x02\x01"+"0123456789abcdef" {
		t.Fatal("unexpected request layout")
	}
	grm2 := macDaemonRequestFrame(macAuthSpec{
		allPublic:       true,
		upstream:        [4]byte{203, 0, 113, 5},
		bypassSystemDNS: true,
	}, [16]byte([]byte("0123456789abcdef")))
	if len(grm2) != 25 || string(grm2[:4]) != "GRM2" || grm2[4] != macFlagBypassDNS || string(grm2[5:9]) != "\xcb\x00\x71\x05" || string(grm2[9:]) != "0123456789abcdef" {
		t.Fatalf("unexpected GRM2 layout: %x", grm2)
	}
	for code, want := range map[byte]error{1: ErrComponent, 70: ErrPermission, 71: ErrConflict, 72: ErrDeviceUnavailable, 73: ErrComponent, 255: ErrComponent} {
		if fd, _, err := macDecodeReply([]byte{code}, -1); fd != -1 || err != want {
			t.Fatalf("status %d returned %v", code, err)
		}
	}
}

// Use only private pairs. A valid payload cannot turn an arbitrary socket
// into a tunnel, and extra rights must be rejected before decoding.
func TestMacDaemonRejectRights(t *testing.T) {
	for _, count := range []int{1, 2} {
		pair, err := macSocketPair()
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(pair[0])
		defer unix.Close(pair[1])
		probe, err := macSocketPair()
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(probe[0])
		fds := []int{probe[1], probe[1]}
		rights := unix.UnixRights(fds[:count]...)
		reply := []byte{1, 0, 1, 192, 0, 2, 2}
		n, err := unix.SendmsgN(pair[0], reply, rights, nil, 0)
		unix.Close(probe[1])
		if err != nil || n != len(reply) {
			t.Fatalf("send: %d %v", n, err)
		}
		if fd, _, err := macReceive(pair[1]); fd >= 0 || err != ErrComponent {
			t.Fatalf("accepted %d injected descriptors", count)
		}
		// Once every received copy is closed, the opposite end sees EOF.
		if n, _, _, _, err := unix.Recvmsg(probe[0], reply, nil, unix.MSG_DONTWAIT); err != nil || n != 0 {
			t.Fatalf("rights still open: %d %v", n, err)
		}
	}
}

func TestMacDaemonFrameEOF(t *testing.T) {
	pair, err := macSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	file := os.NewFile(uintptr(pair[0]), "control")
	defer file.Close()
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(pair[1], []byte{71}); err != nil {
		t.Fatal(err)
	}
	if err := unix.Shutdown(pair[1], unix.SHUT_WR); err != nil {
		t.Fatal(err)
	}
	var reply [8]byte
	n, fd, err := macReadFrame(raw, reply[:])
	if n != 1 || fd != -1 || err != nil || reply[0] != 71 {
		t.Fatalf("failure frame: %d %d %v", n, fd, err)
	}
}

func TestMacDaemonTimeout(t *testing.T) {
	pair, err := macSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	file := os.NewFile(uintptr(pair[0]), "control")
	defer file.Close()
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var hello [20]byte
	n, fd, err := macReadFrame(raw, hello[:])
	if n != 0 || fd != -1 || err != ErrHelperTimeout || backendFailure(err, ErrDeviceUnavailable) != ErrHelperTimeout {
		t.Fatalf("expected a specific helper timeout: %d %d %v", n, fd, err)
	}
}
