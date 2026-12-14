//go:build darwin

package main

import (
	"net"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestDaemonBPFProtocol(t *testing.T) {
	nonce := [16]byte([]byte("0123456789abcdef"))
	req := [24]byte{}
	copy(req[:], "GRB1")
	req[7] = 7 // big-endian interface index
	copy(req[8:], nonce[:])

	index, code := daemonBPFRequest(req, nonce)
	if index != 7 || code != 0 {
		t.Fatalf("valid GRB1 rejected: index=%d code=%d", index, code)
	}
	treq, code := daemonTunnelRequest(req[:], nonce)
	if code != 0 || !treq.passive || treq.ifindex != 7 || treq.allPublic || treq.target != ([4]byte{}) {
		t.Fatalf("valid GRB1 request rejected: %+v code=%d", treq, code)
	}

	grm1 := make([]byte, 24)
	copy(grm1, "GRM1\xc0\x00\x02\x01")
	copy(grm1[8:], nonce[:])
	if treq, code := daemonTunnelRequest(grm1, nonce); code != 0 || treq.passive || treq.target != ([4]byte{192, 0, 2, 1}) {
		t.Fatalf("GRM1 changed by the passive branch: %+v code=%d", treq, code)
	}

	for _, tc := range []struct {
		name string
		mut  func([]byte)
		want int
	}{
		{"nonce", func(b []byte) { b[23] ^= 0xff }, incompatible},
		{"magic", func(b []byte) { b[0] = 'X' }, incompatible},
		{"zero-index", func(b []byte) { b[4], b[5], b[6], b[7] = 0, 0, 0, 0 }, conflict},
		{"high-index", func(b []byte) { b[4] = 0x80 }, conflict},
	} {
		bad := req
		tc.mut(bad[:])
		if _, code := daemonTunnelRequest(bad[:], nonce); code != tc.want {
			t.Fatalf("%s: code=%d want=%d", tc.name, code, tc.want)
		}
	}
}

func TestBPFApplyOptionsIoctlArguments(t *testing.T) {
	// Every BIOC request below takes a pointer; a value passed as the ioctl
	// argument would be dereferenced as an address. The unsafe reads also
	// pin the 4-byte u_int width of the three write requests.
	old := bpfIoctl
	defer func() { bpfIoctl = old }()
	var order []uint
	var values []uint32
	bpfIoctl = func(_ int, req uint, arg unsafe.Pointer) error {
		if arg == nil {
			t.Fatalf("nil argument for ioctl %#x", req)
		}
		order = append(order, req)
		switch req {
		case unix.BIOCSBLEN:
			values = append(values, *(*uint32)(arg))
		case unix.BIOCGBLEN:
			*(*uint32)(arg) = bpfReadBuffer
		case unix.BIOCIMMEDIATE, unix.BIOCSSEESENT:
			values = append(values, *(*uint32)(arg))
		case unix.BIOCSETIF:
			if name := unix.ByteSliceToString((*bpfIfreq)(arg).Name[:]); name != "en0" {
				t.Fatalf("bound interface name %q", name)
			}
		case unix.BIOCGDLT:
			*(*uint32)(arg) = bpfDltEther
		case unix.BIOCGETIF:
			copy((*bpfIfreq)(arg).Name[:], "en0")
		default:
			t.Fatalf("unexpected ioctl %#x", req)
		}
		return nil
	}
	buflen, code := bpfApplyOptions(4242, &net.Interface{Name: "en0"})
	if code != 0 || buflen != bpfReadBuffer {
		t.Fatalf("bpfApplyOptions: buflen=%d code=%d", buflen, code)
	}
	want := []uint{
		unix.BIOCSBLEN, unix.BIOCGBLEN, unix.BIOCIMMEDIATE, unix.BIOCSETIF,
		unix.BIOCGDLT, unix.BIOCSSEESENT, unix.BIOCGETIF,
	}
	if len(order) != len(want) {
		t.Fatalf("unexpected ioctl sequence: %#x", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("ioctl %d = %#x, want %#x", i, order[i], want[i])
		}
	}
	if len(values) != 3 || values[0] != bpfReadBuffer || values[1] != 1 || values[2] != 1 {
		t.Fatalf("unexpected uint32 arguments: %v", values)
	}
}

func TestBPFIoctlUint32PassesPointer(t *testing.T) {
	// FIONBIO is _IOW('f', 126, int) from sys/filio.h. It succeeds only when
	// the kernel receives a pointer to the value; passing the value itself
	// (as unix.IoctlSetInt does) would fail with EFAULT even unprivileged.
	const fionbio = 0x8004667e
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[0])
	defer unix.Close(pair[1])
	if err := bpfIoctlUint32(pair[0], fionbio, 1); err != nil {
		t.Fatalf("FIONBIO rejected a uint32 pointer: %v", err)
	}
	flags, err := unix.FcntlInt(uintptr(pair[0]), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_NONBLOCK == 0 {
		t.Fatalf("O_NONBLOCK not set: flags=%#x err=%v", flags, err)
	}
}

func TestBPFReplyLayout(t *testing.T) {
	reply := bpfReply(0x01020304, 0x00080000)
	if len(reply) != 9 || reply[0] != 2 ||
		string(reply[1:5]) != "\x01\x02\x03\x04" || string(reply[5:9]) != "\x00\x08\x00\x00" {
		t.Fatalf("unexpected BPF reply layout: %x", reply)
	}
}

func TestBPFInterfacePolicy(t *testing.T) {
	for _, name := range []string{"en0", "en1", "en12", "en255"} {
		if !bpfPhysicalName(name) {
			t.Fatalf("rejected physical name %q", name)
		}
	}
	for _, name := range []string{"", "en", "utun0", "en1x", "en-1", "en1234", "en 1", "bridge0"} {
		if bpfPhysicalName(name) {
			t.Fatalf("accepted non-physical name %q", name)
		}
	}

	hw := net.HardwareAddr{0x00, 0x11, 0x22, 0x33, 0x44, 0x55}
	good := net.Interface{Name: "en0", Flags: net.FlagUp | net.FlagRunning | net.FlagBroadcast, HardwareAddr: hw}
	if !bpfEligibleLink(&good) {
		t.Fatal("online Ethernet interface rejected")
	}
	for _, bad := range []net.Interface{
		{Name: "utun0", Flags: net.FlagUp | net.FlagRunning | net.FlagPointToPoint, HardwareAddr: hw},
		{Name: "lo0", Flags: net.FlagUp | net.FlagRunning | net.FlagLoopback, HardwareAddr: hw},
		{Name: "en0", Flags: net.FlagUp, HardwareAddr: hw},
		{Name: "en0", Flags: net.FlagRunning, HardwareAddr: hw},
		{Name: "en0", Flags: net.FlagUp | net.FlagRunning, HardwareAddr: hw[:4]},
	} {
		if bpfEligibleLink(&bad) {
			t.Fatalf("accepted ineligible interface %q flags=%v", bad.Name, bad.Flags)
		}
	}
	if bpfEligibleInterface(&good) {
		t.Fatal("synthetic interface without kernel addresses accepted")
	}

	ipv4 := &net.IPNet{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}
	linkLocal := &net.IPNet{IP: net.IPv4(169, 254, 1, 1), Mask: net.CIDRMask(16, 32)}
	unspecified := &net.IPNet{IP: net.IPv4(0, 0, 0, 0), Mask: net.CIDRMask(24, 32)}
	if !bpfHasIPv4([]net.Addr{&net.IPAddr{IP: net.IPv4(192, 0, 2, 10)}, ipv4}) {
		t.Fatal("valid IPv4 address rejected")
	}
	if !bpfHasIPv4([]net.Addr{linkLocal}) {
		t.Fatal("link-local IPv4 address rejected")
	}
	if bpfHasIPv4([]net.Addr{unspecified, &net.IPAddr{IP: net.IPv4(192, 0, 2, 10)}}) {
		t.Fatal("unspecified or non-IPNet address accepted as IPv4")
	}
}
