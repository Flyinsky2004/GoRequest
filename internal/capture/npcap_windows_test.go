//go:build windows

package capture

import (
	"encoding/binary"
	"errors"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// gr61VersionCString is a package-level C string kept alive for the lifetime
// of the test binary. The fake library function below returns its address, so
// the test proves the version path calls pcap_lib_version instead of reading
// the function entry bytes.
var gr61VersionCString = append(
	[]byte("Npcap version 1.80, based on libpcap version 1.10.5"), 0)

func gr61VersionPointer() uintptr {
	return uintptr(unsafe.Pointer(&gr61VersionCString[0]))
}

func TestGR61NpcapLibVersionCallsFunction(t *testing.T) {
	proc := windows.NewCallback(gr61VersionPointer)
	if proc == 0 {
		t.Fatal("callback registration")
	}
	b := &winNpcapBackend{version: proc}
	got := b.libVersion()
	if got != "Npcap version 1.80, based on libpcap version 1.10.5" {
		t.Fatalf("lib version %q", got)
	}
	if !npcapVersionSupported(got) {
		t.Fatal("official Npcap version string rejected")
	}
	runtime.KeepAlive(gr61VersionCString)
}

func TestGR61NpcapVersionIdentity(t *testing.T) {
	for _, tc := range []struct {
		version string
		ok      bool
	}{
		{"Npcap version 1.80, based on libpcap version 1.10.5", true},
		{"Npcap version 1.0", true},
		{"Npcap version 0.9983", true},
		{"WinPcap version 4.1.3 (packet.dll version 4.1.0.2980)", false},
		{"npcap version 1.80", false},
		{"Npcap version", false},
		{"Npcap version 1", false},
		{"Npcap version 1.", false},
		{"Npcap version .80", false},
		{"Npcap version 1.x", false},
		{"", false},
	} {
		if got := npcapVersionSupported(tc.version); got != tc.ok {
			t.Fatalf("version %q: got %v want %v", tc.version, got, tc.ok)
		}
	}
}

// The header offsets encode the Windows LLP64 layout: two 32-bit time fields
// followed by caplen and len. caplen is checked against the full frame size,
// which covers a maximum IPv4 datagram plus Ethernet/VLAN headers.
func TestGR61NpcapPacketHeader(t *testing.T) {
	if npcapSnaplen < 65535+18 {
		t.Fatalf("snaplen %d does not cover IPv4 + Ethernet/VLAN headers", npcapSnaplen)
	}
	var raw [npcapHeaderSize]byte
	binary.LittleEndian.PutUint32(raw[0:4], 1700000000)
	binary.LittleEndian.PutUint32(raw[4:8], 125000)
	binary.LittleEndian.PutUint32(raw[8:12], 64)
	binary.LittleEndian.PutUint32(raw[12:16], 64)
	pkt, ok := npcapParseHeader(raw)
	if !ok || pkt.sec != 1700000000 || pkt.usec != 125000 || pkt.caplen != 64 ||
		pkt.wireLen != 64 || pkt.data != nil {
		t.Fatal("LLP64 pcap_pkthdr layout")
	}
	binary.LittleEndian.PutUint32(raw[8:12], npcapSnaplen)
	if _, ok := npcapParseHeader(raw); !ok {
		t.Fatal("frame at the snaplen boundary rejected")
	}
	binary.LittleEndian.PutUint32(raw[8:12], npcapSnaplen+1)
	if _, ok := npcapParseHeader(raw); ok {
		t.Fatal("capture length beyond snaplen")
	}
}

var (
	gr61Kernel32    = windows.NewLazySystemDLL("kernel32.dll")
	gr61WideToMulti = gr61Kernel32.NewProc("WideCharToMultiByte")
	gr61MultiToWide = gr61Kernel32.NewProc("MultiByteToWideChar")
)

// gr61ANSIText encodes s in the system ANSI code page, which is the encoding
// Npcap uses for errbuf text. The test skips when the local code page cannot
// represent the fixture losslessly, instead of asserting on substituted text.
func gr61ANSIText(t *testing.T, s string) []byte {
	t.Helper()
	wide, err := windows.UTF16FromString(s)
	if err != nil {
		t.Fatalf("utf16 fixture: %v", err)
	}
	n, _, _ := gr61WideToMulti.Call(0, 0, uintptr(unsafe.Pointer(&wide[0])),
		uintptr(len(wide)), 0, 0, 0, 0)
	if n == 0 {
		t.Skip("system ANSI code page cannot encode the fixture")
	}
	ansi := make([]byte, n)
	if r, _, _ := gr61WideToMulti.Call(0, 0, uintptr(unsafe.Pointer(&wide[0])),
		uintptr(len(wide)), uintptr(unsafe.Pointer(&ansi[0])), uintptr(n), 0, 0); r == 0 {
		t.Skip("system ANSI code page cannot encode the fixture")
	}
	back := make([]uint16, n)
	if r, _, _ := gr61MultiToWide.Call(0, 0, uintptr(unsafe.Pointer(&ansi[0])), uintptr(n),
		uintptr(unsafe.Pointer(&back[0])), uintptr(n)); r == 0 || windows.UTF16ToString(back) != s {
		t.Skip("system ANSI code page cannot round-trip the fixture")
	}
	return ansi
}

func TestGR61NpcapPermissionText(t *testing.T) {
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{"Error opening adapter: Access is denied. (0x5)", true},
		{"The requested operation requires elevation.", true},
		{"拒绝访问。", true},
		{"要求的操作需要提升权限。", true},
		{"存取被拒。", true},
		{"系统找不到指定的文件。", false},
		{"The Npcap driver is not installed.", false},
	} {
		if got := npcapPermissionText(tc.text); got != tc.ok {
			t.Fatalf("permission text %q: got %v want %v", tc.text, got, tc.ok)
		}
	}
}

func TestGR61NpcapOpenErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want error
	}{
		{"Error opening adapter: Access is denied. (0x5)", ErrPermission},
		{"The capture session could not be initiated ... not available to the current user?", ErrPermission},
		{"The requested operation requires elevation.", ErrPermission},
		{"Error opening adapter: The system cannot find the file specified. (0x2)", ErrDeviceUnavailable},
		{"The Npcap driver is not installed.", ErrDeviceUnavailable},
		{"", ErrDeviceUnavailable},
	} {
		errbuf := make([]byte, npcapErrBufSize)
		copy(errbuf, tc.msg)
		if err := npcapOpenError(errbuf); !errors.Is(err, tc.want) {
			t.Fatalf("errbuf %q: got %v want %v", tc.msg, err, tc.want)
		}
	}
}

// Chinese Windows returns localized errbuf bytes in the ANSI code page. The
// mapping must decode them before matching the permission keywords.
func TestGR61NpcapOpenErrorChineseLocale(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want error
	}{
		{"拒绝访问。", ErrPermission},
		{"要求的操作需要提升权限。", ErrPermission},
		{"存取被拒。", ErrPermission},
		{"系统找不到指定的文件。", ErrDeviceUnavailable},
	} {
		errbuf := make([]byte, npcapErrBufSize)
		copy(errbuf, gr61ANSIText(t, tc.msg))
		if err := npcapOpenError(errbuf); !errors.Is(err, tc.want) {
			t.Fatalf("message %q: got %v want %v", tc.msg, err, tc.want)
		}
	}
}
