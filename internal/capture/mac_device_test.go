//go:build darwin

package capture

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMacPolicy(t *testing.T) {
	for exe, want := range map[string]string{
		"app":                              "",
		"/app/../bin/app":                  "",
		"/opt/app":                         "/opt/gorequest-tun-mac",
		"/App Name.app/Contents/MacOS/app": "/App Name.app/Contents/Resources/gorequest-tun-mac",
	} {
		if macHelperPath(exe) != want {
			t.Fatal("unexpected helper path")
		}
	}
	for code, want := range map[int]error{1: ErrPermission, 70: ErrPermission, 71: ErrConflict, 72: ErrDeviceUnavailable, 73: ErrComponent, -1: ErrComponent} {
		if macHelperError(code) != want {
			t.Fatal("unexpected helper error")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if dev, err := openMacDevice(ctx, Config{Mode: ModeTUN, TargetIPv4: "192.0.2.1", Exit: Direct}); dev != nil || err != context.Canceled {
		t.Fatal("cancelled open should not authorize")
	}
	d := &macDevice{target: [4]byte{192, 0, 2, 1}, ctx: ctx, cancel: cancel}
	for _, tc := range []struct {
		direct           bool
		network, address string
		want             error
	}{
		{false, "tcp4", "192.0.2.1:443", ErrTarget},
		{true, "tcp", "192.0.2.1:443", ErrTarget},
		{true, "udp4", "192.0.2.2:53", ErrTarget},
		{true, "udp4", "192.0.2.1:0", ErrTarget},
		{true, "tcp4", "192.0.2.1:443", ErrDial},
	} {
		d.direct = tc.direct
		if conn, err := d.DialContext(t.Context(), tc.network, tc.address); conn != nil || err != tc.want {
			t.Fatal("dial scope or cancellation ignored")
		}
	}
}

func TestMacRejectMissingRights(t *testing.T) {
	pair, err := macSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[0])
	defer unix.Close(pair[1])
	if _, err := unix.Write(pair[1], []byte{1, 0, 1, 192, 0, 2, 2}); err != nil {
		t.Fatal(err)
	}
	if fd, _, err := macReceive(pair[0]); fd != -1 || err != ErrComponent {
		t.Fatal("accepted reply without descriptor")
	}
}

// A private datagram pair exercises the packet boundary without utun,
// authorization, route queries or host network access.
func TestMacPacketBoundary(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	var files [2]*os.File
	for i, fd := range pair {
		unix.CloseOnExec(fd)
		if err := unix.SetNonblock(fd, true); err != nil {
			t.Fatal(err)
		}
		files[i] = os.NewFile(uintptr(fd), "datagram")
		defer files[i].Close()
		if err := files[i].SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	d := &macDevice{ctx: t.Context(), tun: net.Interface{MTU: 1280}, target: [4]byte{192, 0, 2, 1}, file: files[0]}
	d.source = [4]byte{192, 0, 2, 2}
	buf := make([]byte, d.MTU())
	if _, err := d.ReadPacket(buf[1:]); err != io.ErrShortBuffer {
		t.Fatal("accepted short buffer")
	}
	frame := make([]byte, 24)
	frame[4], frame[7] = 0x45, 20
	copy(frame[16:20], d.source[:])
	copy(frame[20:], d.target[:])
	for _, af := range []uint32{unix.AF_INET6, unix.AF_INET} {
		binary.BigEndian.PutUint32(frame, af)
		frame[12] = byte(af) // distinguish the ignored packet from the expected one
		if _, err := files[1].Write(frame); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := d.ReadPacket(buf); err != nil || !bytes.Equal(buf[:n], frame[4:]) {
		t.Fatal("expected IPv4 without Darwin prefix")
	}
	if d.WritePacket(frame[4:]) != ErrTarget {
		t.Fatal("accepted foreign source")
	}
	copy(frame[16:20], d.target[:])
	copy(frame[20:], d.source[:])
	if err := d.WritePacket(frame[4:]); err != nil {
		t.Fatal(err)
	}
	if n, err := files[1].Read(buf); err != nil || !bytes.Equal(buf[:n], frame) {
		t.Fatal("incorrect Darwin frame")
	}
	for _, bad := range [][]byte{nil, frame[4:23], make([]byte, 1281)} {
		if d.WritePacket(bad) != ErrTarget {
			t.Fatal("accepted malformed packet")
		}
	}
}
