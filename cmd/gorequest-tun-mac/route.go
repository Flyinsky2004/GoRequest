//go:build darwin

package main

import (
	"encoding/binary"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// Ask the kernel for the selected route (including its source address).
// A dump alone cannot reproduce Darwin's scoped route selection.
func lookup(target [4]byte, scope int) *route.RouteMessage {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, 0)
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	query := route.RouteMessage{
		Version: unix.RTM_VERSION, Type: unix.RTM_GET,
		ID: uintptr(os.Getpid()), Seq: 1, Index: scope,
		Addrs: []route.Addr{
			unix.RTAX_DST: &route.Inet4Addr{IP: target},
			unix.RTAX_IFP: &route.LinkAddr{},
		},
	}
	if scope != 0 {
		query.Flags = unix.RTF_IFSCOPE
	}
	b, err := query.Marshal()
	if err != nil || unix.SetNonblock(fd, true) != nil {
		return nil
	}
	if n, err := unix.Write(fd, b); err != nil || n != len(b) {
		return nil
	}
	var buf [8192]byte
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if n, err := unix.Poll(poll, 100); err != nil || n == 0 {
			if err != nil && err != unix.EINTR {
				return nil
			}
			continue
		}
		n, err := unix.Read(fd, buf[:])
		if err != nil || n == 0 {
			return nil
		}
		msgs, err := route.ParseRIB(route.RIBTypeRoute, buf[:n])
		if err != nil {
			return nil
		}
		for _, msg := range msgs {
			m, ok := msg.(*route.RouteMessage)
			if !ok || m.ID != query.ID || m.Seq != query.Seq || m.Type != query.Type {
				continue
			}
			if m.Err != nil || m.Index == 0 || m.Flags&unix.RTF_UP == 0 ||
				m.Flags&(unix.RTF_REJECT|unix.RTF_BLACKHOLE|unix.RTF_LOCAL|unix.RTF_BROADCAST) != 0 {
				return nil
			}
			return m
		}
	}
	return nil
}

func originalRoute(target [4]byte) (int, [4]byte, bool) {
	var zero [4]byte
	m := lookup(target, 0)
	if m == nil || m.Flags&unix.RTF_HOST != 0 {
		return 0, zero, false
	}
	source, ok := m.Addrs[unix.RTAX_IFA].(*route.Inet4Addr)
	if !ok || source.IP == zero || source.IP == target {
		return 0, zero, false
	}
	iface, err := net.InterfaceByIndex(m.Index)
	if err != nil || !strings.HasPrefix(iface.Name, "en") || len(iface.Name) <= 2 ||
		strings.Trim(iface.Name[2:], "0123456789") != "" ||
		iface.Flags&(net.FlagUp|net.FlagRunning) != net.FlagUp|net.FlagRunning ||
		iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return 0, zero, false
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return 0, zero, false
	}
	for _, addr := range addrs {
		ip, ok := addr.(*net.IPNet)
		if !ok || localConflict(target, ip) {
			return 0, zero, false
		}
	}
	return m.Index, source.IP, true
}

func localConflict(target [4]byte, subnet *net.IPNet) bool {
	ip := net.IP(target[:])
	if subnet.IP.Equal(ip) {
		return true
	}
	if subnet.IP.To4() == nil || !subnet.Contains(ip) {
		return false
	}
	ones, bits := subnet.Mask.Size()
	if bits != 32 {
		return true
	}
	if ones >= 31 {
		return false
	}
	hostMask := ^binary.BigEndian.Uint32(subnet.Mask)
	host := binary.BigEndian.Uint32(target[:]) & hostMask
	return host == 0 || host == hostMask
}

// Refuse even scoped host routes and gateway addresses. Do not evict
// cached host entries, take over VPN routes or replace a router's path.
func routeFree(target [4]byte) bool {
	b, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return false
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, b)
	return err == nil && noConflict(target, msgs)
}

func noConflict(target [4]byte, msgs []route.Message) bool {
	if len(msgs) == 0 {
		return false
	}
	for _, msg := range msgs {
		m, ok := msg.(*route.RouteMessage)
		if !ok || len(m.Addrs) <= unix.RTAX_NETMASK {
			return false
		}
		if gateway, ok := m.Addrs[unix.RTAX_GATEWAY].(*route.Inet4Addr); ok && gateway.IP == target {
			return false
		}
		if dst, ok := m.Addrs[unix.RTAX_DST].(*route.Inet4Addr); ok && dst.IP == target {
			mask, _ := m.Addrs[unix.RTAX_NETMASK].(*route.Inet4Addr)
			if m.Flags&unix.RTF_HOST != 0 || mask == nil || mask.IP == [4]byte{255, 255, 255, 255} {
				return false
			}
		}
	}
	return true
}
