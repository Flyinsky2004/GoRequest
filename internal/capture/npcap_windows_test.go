//go:build windows

package capture

import (
	"encoding/binary"
	"errors"
	"testing"
)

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
// followed by caplen and len.
func TestGR61NpcapPacketHeader(t *testing.T) {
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
	binary.LittleEndian.PutUint32(raw[8:12], npcapSnaplen+1)
	if _, ok := npcapParseHeader(raw); ok {
		t.Fatal("capture length beyond snaplen")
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
