//go:build darwin

package main

import (
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// BPF_MAXBUFSIZE from net/bpf.h. The tap is read-only and bounded by this
// kernel limit. Only the fixed /dev/bpfN nodes are considered.
const bpfReadBuffer = 0x80000

const (
	bpfMinBuffer = 0x20 // BPF_MINBUFSIZE
	bpfDltEther  = 1    // DLT_EN10MB
)

// daemonBPFRequest validates a GRB1 passive request bound to the daemon's
// per-connection nonce and returns the requested interface index.
func daemonBPFRequest(request [24]byte, nonce [16]byte) (uint32, int) {
	if subtle.ConstantTimeCompare(request[8:], nonce[:]) != 1 || string(request[:4]) != "GRB1" {
		return 0, incompatible
	}
	index := binary.BigEndian.Uint32(request[4:8])
	if index == 0 || index >= 1<<31 {
		return 0, conflict
	}
	return index, 0
}

// bpfReply is distinct from the utun reply: mode byte 2, the validated
// interface index and the buffer length configured by BIOCGBLEN. The
// descriptor follows as a single SCM_RIGHTS right.
func bpfReply(index uint32, buflen int) []byte {
	reply := make([]byte, 9)
	reply[0] = 2
	binary.BigEndian.PutUint32(reply[1:5], index)
	binary.BigEndian.PutUint32(reply[5:9], uint32(buflen))
	return reply
}

// bpfPhysicalName accepts only en<digits> interface names.
func bpfPhysicalName(name string) bool {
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

func bpfHasIPv4(addrs []net.Addr) bool {
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		if ip := ipnet.IP.To4(); ip != nil && !ip.IsUnspecified() {
			return true
		}
	}
	return false
}

// bpfEligibleLink requires an online, non-point-to-point physical Ethernet
// NIC. IPv4 reachability is checked separately against the kernel address
// list.
func bpfEligibleLink(iface *net.Interface) bool {
	return iface != nil && bpfPhysicalName(iface.Name) &&
		iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagRunning != 0 &&
		iface.Flags&(net.FlagPointToPoint|net.FlagLoopback) == 0 && len(iface.HardwareAddr) == 6
}

// bpfEligibleInterface additionally requires an IPv4 address, as enumerated
// by the kernel.
func bpfEligibleInterface(iface *net.Interface) bool {
	// Darwin's Interface.Addrs treats index zero as all interfaces.
	if !bpfEligibleLink(iface) || iface.Index <= 0 {
		return false
	}
	addrs, err := iface.Addrs()
	return err == nil && bpfHasIPv4(addrs)
}

type bpfIfreq struct {
	Name [unix.IFNAMSIZ]byte
	Unit [16]byte
}

func bpfIoctlPtr(fd int, req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// bpfIoctl is the syscall behind every ioctl in this file. Tests replace it
// to check argument widths and layouts without a privileged /dev/bpf node;
// production always uses bpfIoctlPtr.
var bpfIoctl = bpfIoctlPtr

// BIOCSBLEN/BIOCIMMEDIATE/BIOCSSEESENT are _IOW(_IOWR) with a u_int
// argument: the kernel dereferences a pointer to four bytes. unix.IoctlSetInt
// passes the value itself, which would be an invalid address.
func bpfIoctlUint32(fd int, req uint, value uint32) error {
	return bpfIoctl(fd, req, unsafe.Pointer(&value))
}

// BIOCGBLEN and BIOCGDLT are _IOR with a u_int result.
func bpfIoctlGetUint32(fd int, req uint) (uint32, error) {
	var value uint32
	err := bpfIoctl(fd, req, unsafe.Pointer(&value))
	return value, err
}

func bpfSetInterface(fd int, name string) error {
	if name == "" || len(name) >= unix.IFNAMSIZ {
		return unix.EINVAL
	}
	var req bpfIfreq
	copy(req.Name[:], name)
	return bpfIoctl(fd, unix.BIOCSETIF, unsafe.Pointer(&req))
}

func bpfBoundInterface(fd int) (string, error) {
	var req bpfIfreq
	if err := bpfIoctl(fd, unix.BIOCGETIF, unsafe.Pointer(&req)); err != nil {
		return "", err
	}
	return unix.ByteSliceToString(req.Name[:]), nil
}

// openBPFRead opens one free BPF node read-only, binds the requested
// interface and configures immediate, non-promiscuous capture. No path,
// command or BPF program is accepted from the client.
func openBPFRead(index uint32) (int, int, int) {
	if index == 0 || index >= 1<<31 {
		return -1, 0, conflict
	}
	iface, err := net.InterfaceByIndex(int(index))
	if err != nil || !bpfEligibleInterface(iface) {
		return -1, 0, conflict
	}
	fd := -1
	for n := 0; n <= 255; n++ {
		candidate, err := unix.Open("/dev/bpf"+strconv.Itoa(n), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
		if err == nil {
			fd = candidate
			break
		}
		if errors.Is(err, unix.EBUSY) || errors.Is(err, unix.ENOENT) {
			continue
		}
		if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
			return -1, 0, denied
		}
		return -1, 0, unavailable
	}
	if fd < 0 {
		return -1, 0, unavailable
	}
	buflen, code := bpfConfigure(fd, iface)
	if code != 0 {
		unix.Close(fd)
		return -1, 0, code
	}
	return fd, buflen, 0
}

func bpfConfigure(fd int, iface *net.Interface) (int, int) {
	var st unix.Stat_t
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR ||
		flags&unix.O_ACCMODE != unix.O_RDONLY || flags&unix.O_NONBLOCK == 0 {
		return 0, incompatible
	}
	buflen, code := bpfApplyOptions(fd, iface)
	if code != 0 {
		return 0, code
	}
	live, err := net.InterfaceByIndex(iface.Index)
	if err != nil || live.Name != iface.Name || !bpfEligibleInterface(live) {
		return 0, conflict
	}
	flags, err = unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_RDONLY || flags&unix.O_NONBLOCK == 0 {
		return 0, conflict
	}
	return buflen, 0
}

// bpfApplyOptions performs the pointer-argument ioctls. It is split from
// bpfConfigure so the exact request and argument widths are regression-tested
// without a privileged BPF device.
func bpfApplyOptions(fd int, iface *net.Interface) (int, int) {
	if bpfIoctlUint32(fd, unix.BIOCSBLEN, bpfReadBuffer) != nil {
		return 0, unavailable
	}
	buflen, err := bpfIoctlGetUint32(fd, unix.BIOCGBLEN)
	if err != nil || buflen < bpfMinBuffer || buflen > bpfReadBuffer {
		return 0, unavailable
	}
	if bpfIoctlUint32(fd, unix.BIOCIMMEDIATE, 1) != nil {
		return 0, unavailable
	}
	// Never enable BIOCPROMISC: only traffic addressed to/from this host is
	// observed. BIOCSSEESENT keeps locally transmitted frames visible so the
	// tap is bidirectional.
	if bpfSetInterface(fd, iface.Name) != nil {
		return 0, conflict
	}
	dlt, err := bpfIoctlGetUint32(fd, unix.BIOCGDLT)
	if err != nil || dlt != bpfDltEther {
		return 0, incompatible
	}
	if bpfIoctlUint32(fd, unix.BIOCSSEESENT, 1) != nil {
		return 0, unavailable
	}
	bound, err := bpfBoundInterface(fd)
	if err != nil || bound != iface.Name {
		return 0, conflict
	}
	return int(buflen), 0
}

// transferBPFReq opens the tap and hands the descriptor to the desktop only
// after re-checking the live caller. The helper closes its copy afterwards.
func transferBPFReq(control int, index uint32, authorized func() bool) int {
	if index == 0 || index >= 1<<31 {
		return conflict
	}
	if !authorized() {
		return denied
	}
	fd, buflen, code := openBPFRead(index)
	if code != 0 {
		return code
	}
	defer unix.Close(fd)
	if !authorized() {
		return denied
	}
	reply := bpfReply(index, buflen)
	n, err := unix.SendmsgN(control, reply, unix.UnixRights(fd), nil, unix.MSG_NOSIGNAL)
	if err != nil || n != len(reply) {
		return unavailable
	}
	return 0
}
