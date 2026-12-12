//go:build darwin

package main

import (
	"net"
	"testing"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func TestMacHelperRequest(t *testing.T) {
	if _, ok := parseTarget([]byte("GRM1\xc0\x00\x02\x01")); !ok {
		t.Fatal("valid request rejected")
	}
	for _, req := range []string{
		"", "GRM1", "GRM2\xc0\x00\x02\x01", "GRM1\xc0\x00\x02\x01x",
		"GRM1\x00\x01\x02\x03", "GRM1\x7f\x00\x00\x01", "GRM1\xa9\xfe\x00\x01",
		"GRM1\xe0\x00\x00\x01", "GRM1\xf0\x00\x00\x01",
	} {
		if _, ok := parseTarget([]byte(req)); ok {
			t.Fatal("accepted invalid request")
		}
	}
	for _, name := range []string{"", "en0", "utun", "utun00", "utun-1", "utun1;"} {
		if validName(name) {
			t.Fatal("accepted invalid device name")
		}
	}
	if !validName("utun0") || signingTeam("TeamIdentifier=AB12345678\n") != "AB12345678" {
		t.Fatal("valid device name or team rejected")
	}
	for _, line := range []string{"", "TeamIdentifier=not set", "TeamIdentifier=AB1234567\"", "TeamIdentifier=AB123456789"} {
		if signingTeam(line) != "" {
			t.Fatal("accepted malformed team")
		}
	}
}

func TestMacLocalConflicts(t *testing.T) {
	for _, tc := range []struct {
		bits int
		last byte
		want bool
	}{
		{24, 0, true}, {24, 255, true}, {24, 1, true}, {24, 2, false},
		{26, 63, true}, {26, 64, false}, {31, 0, false}, {31, 1, true},
		{32, 1, true}, {32, 2, false},
	} {
		subnet := &net.IPNet{IP: net.IPv4(192, 0, 2, 1), Mask: net.CIDRMask(tc.bits, 32)}
		if localConflict([4]byte{192, 0, 2, tc.last}, subnet) != tc.want {
			t.Fatalf("unexpected conflict for /%d ending %d", tc.bits, tc.last)
		}
	}
}

func TestMacRouteConflicts(t *testing.T) {
	target := [4]byte{192, 0, 2, 1}
	m := &route.RouteMessage{Addrs: make([]route.Addr, unix.RTAX_MAX)}
	msgs := []route.Message{m}
	m.Addrs[unix.RTAX_DST] = &route.Inet4Addr{}
	m.Addrs[unix.RTAX_NETMASK] = &route.Inet4Addr{}
	if noConflict(target, nil) || !noConflict(target, msgs) {
		t.Fatal("missing or default route")
	}
	m.Addrs[unix.RTAX_GATEWAY] = &route.Inet4Addr{IP: target}
	if noConflict(target, msgs) {
		t.Fatal("gateway takeover")
	}
	m.Addrs[unix.RTAX_GATEWAY] = nil
	m.Addrs[unix.RTAX_DST] = &route.Inet4Addr{IP: target}
	for _, flags := range []int{unix.RTF_HOST, unix.RTF_HOST | unix.RTF_IFSCOPE, unix.RTF_HOST | unix.RTF_WASCLONED} {
		m.Flags = flags
		if noConflict(target, msgs) {
			t.Fatal("existing host route accepted")
		}
	}
	m.Flags = 0
	m.Addrs[unix.RTAX_NETMASK] = &route.Inet4Addr{IP: [4]byte{255, 255, 255, 255}}
	if noConflict(target, msgs) {
		t.Fatal("existing /32 accepted")
	}
}

func TestMacPublicRouteHelpers(t *testing.T) {
	req, code := parseTunnelRequest([]byte{'G', 'R', 'M', '2', flagBypassSystemDNS, 203, 0, 113, 5})
	if code != 0 || !req.allPublic || !req.bypassSystemDNS || req.upstream != ([4]byte{203, 0, 113, 5}) {
		t.Fatalf("valid GRM2 rejected: req=%+v code=%d", req, code)
	}
	req, code = parseTunnelRequest([]byte{'G', 'R', 'M', '2', 0, 0, 0, 0, 0})
	if code != 0 || !req.allPublic || req.bypassSystemDNS || req.upstream != ([4]byte{}) {
		t.Fatalf("valid direct GRM2 rejected: req=%+v code=%d", req, code)
	}
	if _, code := parseTunnelRequest([]byte{'G', 'R', 'M', '2', 2, 0, 0, 0, 0}); code != incompatible {
		t.Fatalf("unknown GRM2 flag accepted: code=%d", code)
	}
	if _, code := parseTunnelRequest([]byte{'G', 'R', 'M', '2', 0, 224, 0, 0, 1}); code != conflict {
		t.Fatalf("multicast upstream accepted: code=%d", code)
	}

	m := &route.RouteMessage{Addrs: make([]route.Addr, unix.RTAX_MAX)}
	m.Addrs[unix.RTAX_DST] = &route.Inet4Addr{}
	m.Addrs[unix.RTAX_NETMASK] = &route.Inet4Addr{}
	if !noSplitConflict([]route.Message{m}) {
		t.Fatal("default /0 route treated as split conflict")
	}
	m.Addrs[unix.RTAX_NETMASK] = &route.Inet4Addr{IP: [4]byte{128, 0, 0, 0}}
	if noSplitConflict([]route.Message{m}) {
		t.Fatal("existing unscoped 0.0.0.0/1 not flagged as conflict")
	}
	m.Flags = unix.RTF_IFSCOPE
	if !noSplitConflict([]route.Message{m}) {
		t.Fatal("scoped /1 flagged as unscoped conflict")
	}
}
