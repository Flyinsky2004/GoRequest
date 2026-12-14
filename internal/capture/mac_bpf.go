//go:build darwin

package capture

import (
	"encoding/binary"
	"net"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	macBPFReplyMode byte = 2
	macBPFDltEther       = 1
	macBPFMinBuffer      = 0x20
	macBPFMaxBuffer      = 0x80000 // BPF_MAXBUFSIZE
	// The helper rejects indexes outside this range, so a positive Go index
	// can never be truncated to uint32 or a negative int on the wire.
	macBPFMaxIndex = 1<<31 - 1
)

// macBPFRequest builds the GRB1 passive request: magic, big-endian interface
// index and the daemon's per-connection nonce. GRM1/GRM2 are unchanged.
func macBPFRequest(index uint32, nonce [16]byte) [24]byte {
	var request [24]byte
	copy(request[:], "GRB1")
	binary.BigEndian.PutUint32(request[4:8], index)
	copy(request[8:], nonce[:])
	return request
}

// macEthernetName accepts only en<digits> names for the passive tap.
func macEthernetName(name string) bool {
	digits, ok := strings.CutPrefix(name, "en")
	if !ok || digits == "" || len(digits) > 3 {
		return false
	}
	for _, ch := range digits {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

// macDecodeBPFReply accepts only the dedicated BPF reply (mode byte 2) and
// verifies the received descriptor instead of trusting the helper: it must be
// the character device bound to the requested Ethernet interface, read-only,
// non-blocking, with the declared DLT and a bounded buffer. Every failure
// closes the descriptor. The utun decoder is not involved or weakened.
func macDecodeBPFReply(reply []byte, fd int, want int) (int, error) {
	if fd < 0 {
		if len(reply) == 1 && reply[0] >= 70 && reply[0] <= 73 {
			return -1, macHelperError(int(reply[0]))
		}
		return -1, ErrComponent
	}
	if len(reply) != 9 || reply[0] != macBPFReplyMode || want <= 0 ||
		int(binary.BigEndian.Uint32(reply[1:5])) != want ||
		!macBPFDescriptorOK(fd, want, int(binary.BigEndian.Uint32(reply[5:9]))) {
		unix.Close(fd)
		return -1, ErrComponent
	}
	return fd, nil
}

func macBPFDescriptorOK(fd int, want, buflen int) bool {
	var st unix.Stat_t
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR ||
		flags&unix.O_ACCMODE != unix.O_RDONLY || flags&unix.O_NONBLOCK == 0 ||
		buflen < macBPFMinBuffer || buflen > macBPFMaxBuffer {
		return false
	}
	if got, err := unix.IoctlGetInt(fd, unix.BIOCGBLEN); err != nil || got != buflen {
		return false
	}
	if dlt, err := unix.IoctlGetInt(fd, unix.BIOCGDLT); err != nil || dlt != macBPFDltEther {
		return false
	}
	name, err := macBPFBoundName(fd)
	if err != nil || !macEthernetName(name) {
		return false
	}
	live, err := net.InterfaceByIndex(want)
	if err != nil || live.Name != name || live.Flags&(net.FlagUp|net.FlagRunning) != net.FlagUp|net.FlagRunning ||
		live.Flags&(net.FlagPointToPoint|net.FlagLoopback) != 0 || len(live.HardwareAddr) != 6 {
		return false
	}
	return unix.SetNonblock(fd, true) == nil
}

type macBPFIfreq struct {
	Name [unix.IFNAMSIZ]byte
	Unit [16]byte
}

func macIoctlPtr(fd int, req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func macBPFBoundName(fd int) (string, error) {
	var req macBPFIfreq
	if err := macIoctlPtr(fd, unix.BIOCGETIF, unsafe.Pointer(&req)); err != nil {
		return "", err
	}
	return unix.ByteSliceToString(req.Name[:]), nil
}
