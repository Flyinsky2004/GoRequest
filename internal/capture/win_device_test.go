//go:build windows

package capture

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"io"
	"testing"

	"golang.org/x/sys/windows"
)

// Pure boundary checks: no UAC, device creation, packet injection or dialing.
func TestWinRejectsBeforeElevation(t *testing.T) {
	cfg := Config{Mode: ModeTUN, Exit: Direct, TargetIPv4: "192.0.2.7"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if d, err := openWinDevice(ctx, cfg); d != nil || err != context.Canceled {
		t.Fatal("canceled open")
	}
	cfg.TargetIPv4 = "127.0.0.1"
	if d, err := openWinDevice(context.Background(), cfg); d != nil || err != ErrTarget {
		t.Fatal("local target")
	}
	for _, msg := range [][]byte{nil, make([]byte, 19), make([]byte, 21), make([]byte, 20),
		append([]byte{127, 0, 0, 1}, make([]byte, 16)...),
		append([]byte{192, 0, 2, 7, 192, 0, 2, 7}, make([]byte, 12)...)} {
		if _, _, _, err := winRequest(msg); err != ErrPermission {
			t.Fatal("invalid helper request")
		}
	}
}

func TestWinNoDirectFallback(t *testing.T) {
	d := &winDevice{target: winIP{192, 0, 2, 7}}
	for _, tc := range []struct {
		direct        bool
		network, addr string
	}{
		{false, "tcp4", "192.0.2.7:443"},
		{false, "udp4", "192.0.2.7:53"},
		{true, "tcp", "192.0.2.7:443"},
		{true, "udp4", "192.0.2.8:53"},
		{true, "tcp4", "example.invalid:80"},
	} {
		d.direct = tc.direct
		if c, err := d.DialContext(context.Background(), tc.network, tc.addr); c != nil || err != ErrLoop {
			t.Fatal("unexpected dial")
		}
	}
}

func TestWinPacketBoundary(t *testing.T) {
	src, dst := winIP{198, 18, 1, 5}, winIP{192, 0, 2, 7}
	d := &winDevice{local: src, target: dst}
	if n, err := d.ReadPacket(make([]byte, winMTU-1)); n != 0 || err != io.ErrShortBuffer {
		t.Fatal("short read buffer")
	}
	b := make([]byte, winMTU)
	b[0] = 0x45
	binary.BigEndian.PutUint16(b[2:], winMTU)
	copy(b[12:], src[:])
	copy(b[16:], dst[:])
	if !winPacket(b, src, dst) || winPacket(b, dst, src) || d.WritePacket(b) != ErrTarget {
		t.Fatal("address direction")
	}
	for _, bad := range [][]byte{nil, b[:19], b[:winMTU-1], append(b, 0)} {
		if winPacket(bad, src, dst) {
			t.Fatal("bad frame length")
		}
	}
	for _, v := range []byte{0x44, 0x65, 0x4f} {
		b[0], b[2], b[3] = v, 0, 20
		if winPacket(b[:20], src, dst) {
			t.Fatal("invalid header")
		}
	}
}

func TestWinHostRouteScope(t *testing.T) {
	ip := winIP{192, 0, 2, 7}
	addr := winSockaddr(ip)
	r := winHostRoute(42, ip) // InitializeIpForwardEntry fills memory only.
	if r.InterfaceLuid != 42 || r.DestinationPrefix.Prefix != addr || r.DestinationPrefix.PrefixLength != 32 ||
		r.NextHop != winSockaddr(winIP{}) || r.SitePrefixLength != 0 || r.Metric != 0 || r.Protocol != windows.MIB_IPPROTO_NETMGMT ||
		r.Loopback != 0 || r.AutoconfigureAddress != 0 || r.Publish != 0 || r.Immortal != 0 {
		t.Fatal("route scope")
	}
	if !winConflict(r, addr, 0) || !winConflict(r, addr, 41) || winConflict(r, addr, 42) {
		t.Fatal("host route ownership")
	}
	r.DestinationPrefix.PrefixLength = 0
	if winConflict(r, addr, 0) {
		t.Fatal("default route")
	}
	r.NextHop = addr
	if !winConflict(r, addr, 0) {
		t.Fatal("target is a gateway")
	}
	up := winIP{198, 18, 1, 8}
	if winLocalIP(ip, ip, up) || winLocalIP(up, ip, up) || winLocalIP(up, up, ip) || !winLocalIP(winIP{198, 19, 1, 9}, ip, up) {
		t.Fatal("session address collision")
	}
}

func TestWinImageAndArchitecture(t *testing.T) {
	x64, h64 := winRelease("amd64")
	arm, harm := winRelease("arm64")
	if x64 != pe.IMAGE_FILE_MACHINE_AMD64 || arm != pe.IMAGE_FILE_MACHINE_ARM64 || h64 == harm {
		t.Fatal("image architecture")
	}
	for _, hash := range []string{h64, harm} {
		if b, err := hex.DecodeString(hash); err != nil || len(b) != 32 {
			t.Fatal("invalid pin")
		}
	}
	if machine, hash := winRelease("386"); machine != 0 || hash != "" {
		t.Fatal("unsupported architecture")
	}
	var data [90]byte
	copy(data[:], "MZ")
	data[60] = 64
	copy(data[64:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(data[68:], arm)
	binary.LittleEndian.PutUint16(data[86:], pe.IMAGE_FILE_DLL)
	binary.LittleEndian.PutUint16(data[88:], 0x20b)
	f := bytes.NewReader(data[:])
	if !winImage(f, arm, true) || winImage(f, x64, true) || winImage(f, arm, false) || winImage(bytes.NewReader(data[:89]), arm, true) {
		t.Fatal("PE header mismatch")
	}
}

func TestWinFailureStatus(t *testing.T) {
	if !winExistingAdapter(`SWD\Wintun\one`) || !winExistingAdapter(`ROOT\WINTUN\0000`) ||
		winExistingAdapter(`SWD\WintunOther\one`) || winExistingAdapter(`PCI\example`) {
		t.Fatal("Wintun conflict detection")
	}
	for code, want := range map[uint32]error{
		winClosed: nil, winDenied: ErrPermission, winMissing: ErrComponent, winBusy: ErrConflict,
		winUnavailable: ErrDeviceUnavailable, winDirty: ErrCleanup, 0: ErrCleanup, 0xc0000005: ErrCleanup,
	} {
		if winResult(code) != want {
			t.Fatalf("exit code %d", code)
		}
	}
	if winIPError(uintptr(windows.ERROR_OBJECT_ALREADY_EXISTS)) != ErrConflict ||
		winIPError(uintptr(windows.ERROR_ACCESS_DENIED)) != ErrPermission {
		t.Fatal("IP Helper failure mapping")
	}
	if err := (&winNetwork{}).remove(); err != nil {
		t.Fatal("unowned rollback")
	}
}

func TestWinRollbackOwnership(t *testing.T) {
	var order string
	n := winNetwork{releaseAddr: func() uintptr { order += "a"; return 0 }}
	if err := n.remove(); err != nil || order != "a" {
		t.Fatal("partial open rollback")
	}
	order = ""
	n = winNetwork{
		releaseRoute: func() uintptr { order += "r"; return uintptr(windows.ERROR_ACCESS_DENIED) },
		releaseAddr:  func() uintptr { order += "a"; return 0 },
	}
	if err := n.remove(); err != ErrCleanup || order != "ra" {
		t.Fatal("failed route rollback must still release address")
	}
	if err := n.remove(); err != nil || order != "ra" {
		t.Fatal("duplicate release")
	}
}
