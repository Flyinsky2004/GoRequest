//go:build darwin

package main

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"

	"gorequest/internal/tunroute"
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

func lookupDefault() *route.RouteMessage {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, 0)
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	query := route.RouteMessage{
		Version: unix.RTM_VERSION, Type: unix.RTM_GET,
		ID: uintptr(os.Getpid()), Seq: 2,
		Addrs: []route.Addr{
			unix.RTAX_DST:     &route.Inet4Addr{},
			unix.RTAX_NETMASK: &route.Inet4Addr{},
			unix.RTAX_IFP:     &route.LinkAddr{},
		},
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

func originalDefaultRoute() (int, [4]byte, [4]byte, bool) {
	var zero [4]byte
	m := lookupDefault()
	if m == nil || m.Flags&unix.RTF_HOST != 0 {
		return 0, zero, zero, false
	}
	source, ok := m.Addrs[unix.RTAX_IFA].(*route.Inet4Addr)
	if !ok || source.IP == zero {
		return 0, zero, zero, false
	}
	iface, err := net.InterfaceByIndex(m.Index)
	if err != nil || !strings.HasPrefix(iface.Name, "en") || len(iface.Name) <= 2 ||
		strings.Trim(iface.Name[2:], "0123456789") != "" ||
		iface.Flags&(net.FlagUp|net.FlagRunning) != net.FlagUp|net.FlagRunning ||
		iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return 0, zero, zero, false
	}
	var gateway [4]byte
	if gw, ok := m.Addrs[unix.RTAX_GATEWAY].(*route.Inet4Addr); ok {
		gateway = gw.IP
	}
	return m.Index, source.IP, gateway, true
}

func splitRoutesFree() bool {
	b, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return false
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, b)
	return err == nil && noSplitConflict(msgs)
}

// Refuse to install wide public TUN routes if another VPN/tunnel already owns
// unscoped 0.0.0.0/1 or 128.0.0.0/1 split routes.
func noSplitConflict(msgs []route.Message) bool {
	if len(msgs) == 0 {
		return false
	}
	for _, msg := range msgs {
		m, ok := msg.(*route.RouteMessage)
		if !ok || len(m.Addrs) <= unix.RTAX_NETMASK {
			return false
		}
		if m.Flags&unix.RTF_IFSCOPE != 0 {
			continue
		}
		dst, ok := m.Addrs[unix.RTAX_DST].(*route.Inet4Addr)
		if !ok {
			continue
		}
		mask, ok := m.Addrs[unix.RTAX_NETMASK].(*route.Inet4Addr)
		if !ok {
			continue
		}
		if mask.IP == ([4]byte{128, 0, 0, 0}) &&
			(dst.IP == ([4]byte{0, 0, 0, 0}) || dst.IP == ([4]byte{128, 0, 0, 0})) {
			return false
		}
	}
	return true
}

func chooseUTunPeer(excludes ...[4]byte) ([4]byte, bool) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return [4]byte{}, false
	}
	for last := byte(1); last < 255; last++ {
		cand := [4]byte{198, 18, 254, last}
		skip := false
		for _, ex := range excludes {
			if cand == ex {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		for _, addr := range addrs {
			ip, ok := addr.(*net.IPNet)
			if ok && localConflict(cand, ip) {
				skip = true
				break
			}
		}
		if !skip && routeFree(cand) {
			return cand, true
		}
	}
	return [4]byte{}, false
}

func systemPublicDNS(maxCount int) []netip.Addr {
	f, err := os.Open("/etc/resolv.conf")
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil
	}
	return tunroute.ParseResolvConfIPv4(string(data), maxCount)
}

func collectPublicExcludes(gateway, upstream [4]byte, bypassDNS bool) []netip.Prefix {
	var excludes []netip.Prefix
	addHost := func(raw [4]byte) {
		if raw == ([4]byte{}) {
			return
		}
		ip := netip.AddrFrom4(raw)
		if tunroute.IsPublicUnicastIPv4(ip) {
			excludes = append(excludes, netip.PrefixFrom(ip, 32))
		}
	}
	addHost(upstream)
	addHost(gateway)
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipnet.IP.To4()
			if v4 == nil {
				continue
			}
			ones, bits := ipnet.Mask.Size()
			if bits != 32 || ones < 8 || ones > 32 {
				continue
			}
			ip := netip.AddrFrom4([4]byte(v4))
			if tunroute.IsPublicUnicastIPv4(ip) {
				excludes = append(excludes, netip.PrefixFrom(ip, ones).Masked())
			}
		}
	}
	if bypassDNS {
		for _, dns := range systemPublicDNS(4) {
			excludes = append(excludes, netip.PrefixFrom(dns, 32))
		}
	}
	return excludes
}

func prefixMask4(bits int) [4]byte {
	var mask uint32
	if bits > 0 {
		mask = ^uint32(0) << (32 - bits)
	}
	var out [4]byte
	binary.BigEndian.PutUint32(out[:], mask)
	return out
}

func marshalAddRoute(tunIndex int, tunName string, seq int, pfx netip.Prefix) ([]byte, error) {
	pfx = pfx.Masked()
	msg := route.RouteMessage{
		Version: unix.RTM_VERSION,
		Type:    unix.RTM_ADD,
		Flags:   unix.RTF_UP | unix.RTF_STATIC,
		ID:      uintptr(os.Getpid()),
		Seq:     seq,
		Index:   tunIndex,
		Addrs: []route.Addr{
			unix.RTAX_DST:     &route.Inet4Addr{IP: pfx.Addr().As4()},
			unix.RTAX_GATEWAY: &route.LinkAddr{Index: tunIndex, Name: tunName},
			unix.RTAX_NETMASK: &route.Inet4Addr{IP: prefixMask4(pfx.Bits())},
		},
	}
	return msg.Marshal()
}

func installPublicRoutes(tunIndex int, tunName string, routes []netip.Prefix) int {
	if len(routes) == 0 {
		return conflict
	}
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, 0)
	if err != nil {
		return unavailable
	}
	defer unix.Close(fd)
	for i, pfx := range routes {
		b, err := marshalAddRoute(tunIndex, tunName, 100+i, pfx)
		if err != nil {
			return unavailable
		}
		if n, err := unix.Write(fd, b); err != nil || n != len(b) {
			if err == unix.EEXIST {
				return conflict
			}
			return unavailable
		}
	}
	return 0
}
