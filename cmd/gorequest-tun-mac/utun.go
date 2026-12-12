//go:build darwin

package main

import (
	"net"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"

	"gorequest/internal/tunroute"
)

const (
	sysProtoControl = 2
	utunOptIfName   = 2
)

func openTunnel(target [4]byte, original int, source [4]byte) (int, int) {
	fd, err := unix.Socket(unix.AF_SYSTEM, unix.SOCK_DGRAM, sysProtoControl)
	if err != nil {
		return -1, unavailable
	}
	var ctl unix.CtlInfo
	copy(ctl.Name[:], "com.apple.net.utun_control")
	// Unit zero requests a fresh kernel-assigned interface.
	if unix.IoctlCtlInfo(fd, &ctl) != nil || unix.Connect(fd, &unix.SockaddrCtl{ID: ctl.Id}) != nil {
		unix.Close(fd)
		return -1, unavailable
	}
	name, err := unix.GetsockoptString(fd, sysProtoControl, utunOptIfName)
	if err != nil || !validName(name) {
		unix.Close(fd)
		return -1, unavailable
	}
	if status := configure(name, target, original, source); status != 0 {
		unix.Close(fd)
		return -1, status
	}
	return fd, 0
}

func validName(name string) bool {
	unit, ok := strings.CutPrefix(name, "utun")
	n, err := strconv.ParseUint(unit, 10, 32)
	return ok && len(name) < unix.IFNAMSIZ && err == nil && strconv.FormatUint(n, 10) == unit
}

func configure(name string, target [4]byte, original int, source [4]byte) int {
	tun, err := net.InterfaceByName(name)
	const required = net.FlagUp | net.FlagRunning | net.FlagPointToPoint
	if err != nil || tun.Index == original || tun.Flags&required != required {
		return unavailable
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return unavailable
	}
	defer unix.Close(fd)

	// ifaliasreq on a point-to-point device installs the peer host route
	// with the lifetime of this ifaddr. Borrow the existing local IPv4,
	// never claim a second destination or add a subnet/default route.
	ip := func(addr [4]byte) unix.RawSockaddrInet4 {
		return unix.RawSockaddrInet4{Len: unix.SizeofSockaddrInet4, Family: unix.AF_INET, Addr: addr}
	}
	alias := struct {
		Name              [unix.IFNAMSIZ]byte
		Local, Peer, Mask unix.RawSockaddrInet4
	}{Local: ip(source), Peer: ip(target), Mask: ip([4]byte{255, 255, 255, 255})}
	copy(alias.Name[:], name)
	if !routeFree(target) {
		return conflict
	}
	// x/sys has no Darwin ifaliasreq wrapper.
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), unix.SIOCAIFADDR, uintptr(unsafe.Pointer(&alias)))
	switch errno {
	case 0:
	case unix.EEXIST, unix.EADDRINUSE:
		return conflict
	default:
		return unavailable
	}
	// Both paths must work before the capability can leave this process.
	host := lookup(target, 0)
	if host == nil || host.Index != tun.Index || host.Flags&(unix.RTF_HOST|unix.RTF_IFSCOPE) != unix.RTF_HOST {
		return conflict
	}
	dst, ok := host.Addrs[unix.RTAX_DST].(*route.Inet4Addr)
	if !ok || dst.IP != target {
		return conflict
	}
	bound := lookup(target, original)
	if bound == nil || bound.Index != original {
		return conflict
	}
	return 0
}

func openPublicTunnel(original int, source, gateway, upstream [4]byte, bypassDNS bool) (int, int) {
	if !splitRoutesFree() {
		return -1, conflict
	}
	peer, ok := chooseUTunPeer(source, gateway, upstream)
	if !ok {
		return -1, conflict
	}
	fd, err := unix.Socket(unix.AF_SYSTEM, unix.SOCK_DGRAM, sysProtoControl)
	if err != nil {
		return -1, unavailable
	}
	var ctl unix.CtlInfo
	copy(ctl.Name[:], "com.apple.net.utun_control")
	if unix.IoctlCtlInfo(fd, &ctl) != nil || unix.Connect(fd, &unix.SockaddrCtl{ID: ctl.Id}) != nil {
		unix.Close(fd)
		return -1, unavailable
	}
	name, err := unix.GetsockoptString(fd, sysProtoControl, utunOptIfName)
	if err != nil || !validName(name) {
		unix.Close(fd)
		return -1, unavailable
	}
	if status := configurePublic(name, peer, original, source, gateway, upstream, bypassDNS); status != 0 {
		// Closing fd tears down utunN and purges every route bound to it.
		unix.Close(fd)
		return -1, status
	}
	return fd, 0
}

func configurePublic(name string, peer [4]byte, original int, source, gateway, upstream [4]byte, bypassDNS bool) int {
	tun, err := net.InterfaceByName(name)
	const required = net.FlagUp | net.FlagRunning | net.FlagPointToPoint
	if err != nil || tun.Index == original || tun.Flags&required != required {
		return unavailable
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return unavailable
	}
	defer unix.Close(fd)

	ip := func(addr [4]byte) unix.RawSockaddrInet4 {
		return unix.RawSockaddrInet4{Len: unix.SizeofSockaddrInet4, Family: unix.AF_INET, Addr: addr}
	}
	alias := struct {
		Name              [unix.IFNAMSIZ]byte
		Local, Peer, Mask unix.RawSockaddrInet4
	}{Local: ip(source), Peer: ip(peer), Mask: ip([4]byte{255, 255, 255, 255})}
	copy(alias.Name[:], name)
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), unix.SIOCAIFADDR, uintptr(unsafe.Pointer(&alias)))
	switch errno {
	case 0:
	case unix.EEXIST, unix.EADDRINUSE:
		return conflict
	default:
		return unavailable
	}

	routes := tunroute.PublicIPv4Routes(collectPublicExcludes(gateway, upstream, bypassDNS))
	if status := installPublicRoutes(tun.Index, name, routes); status != 0 {
		return status
	}
	probe, ok := tunroute.ProbePublicIPv4(routes)
	if !ok {
		return conflict
	}
	host := lookup(probe.As4(), 0)
	if host == nil || host.Index != tun.Index || host.Flags&unix.RTF_IFSCOPE != 0 {
		return conflict
	}
	bound := lookup(probe.As4(), original)
	if bound == nil || bound.Index != original {
		return conflict
	}
	return 0
}
