package tunroute

import (
	"net/netip"
	"testing"
)

func TestPublicIPv4RoutesDisjointAndExact(t *testing.T) {
	extra := []netip.Prefix{
		netip.MustParsePrefix("8.8.8.8/32"),
		netip.MustParsePrefix("1.1.1.1/32"),
		netip.MustParsePrefix("203.0.113.5/32"),
		netip.MustParsePrefix("0.0.0.0/0"), // invalid extra exclude must be ignored
	}
	routes := PublicIPv4Routes(extra)
	if len(routes) == 0 || len(routes) > 256 {
		t.Fatalf("unexpected route count: %d", len(routes))
	}

	contains := func(ip netip.Addr) bool {
		for _, r := range routes {
			if r.Contains(ip) {
				return true
			}
		}
		return false
	}

	// Verify every prefix has bits >= 1 and is strictly disjoint and sorted.
	var prevEnd uint64
	hasPrev := false
	for _, r := range routes {
		if !r.IsValid() || !r.Addr().Is4() || r.Bits() < 1 || r.Bits() > 32 {
			t.Fatalf("invalid route prefix: %v", r)
		}
		rng, ok := prefixToRange(r)
		if !ok {
			t.Fatalf("range conversion failed for %v", r)
		}
		if hasPrev && uint64(rng.start) <= prevEnd {
			t.Fatalf("overlapping or unsorted prefix %v after end %d", r, prevEnd)
		}
		prevEnd = uint64(rng.end)
		hasPrev = true
	}

	// Private, loopback, link-local, CGNAT, multicast, reserved, and explicit excludes must NOT be matched.
	for _, raw := range []string{
		"0.0.0.0", "0.255.255.255",
		"10.0.0.1", "10.255.255.254",
		"100.64.0.1", "100.127.255.254",
		"127.0.0.1", "127.0.0.53",
		"169.254.1.1",
		"172.16.0.1", "172.31.255.254",
		"192.0.0.1",
		"192.168.0.1", "192.168.1.1",
		"198.18.0.1", "198.19.255.254",
		"224.0.0.1", "239.255.255.250",
		"240.0.0.1", "255.255.255.255",
		"8.8.8.8", "1.1.1.1", "203.0.113.5",
	} {
		ip := netip.MustParseAddr(raw)
		if contains(ip) {
			t.Errorf("excluded IP %s was covered by PublicIPv4Routes", raw)
		}
	}

	// Neighboring public unicast IPs and TEST-NETs must be covered.
	for _, raw := range []string{
		"1.0.0.1", "1.1.1.0", "1.1.1.2",
		"8.8.8.7", "8.8.8.9", "8.8.4.4",
		"9.255.255.255", "11.0.0.1",
		"93.184.216.34",
		"100.63.255.255", "100.128.0.1",
		"172.15.255.255", "172.32.0.1",
		"192.0.2.1", "198.51.100.10", "203.0.113.4", "203.0.113.6",
		"223.255.255.254",
	} {
		ip := netip.MustParseAddr(raw)
		if !contains(ip) {
			t.Errorf("public IP %s was missing from PublicIPv4Routes", raw)
		}
	}

	probe, ok := ProbePublicIPv4(routes)
	if !ok || !contains(probe) {
		t.Fatalf("ProbePublicIPv4 failed: %v %t", probe, ok)
	}
}

func TestParseResolvConfIPv4(t *testing.T) {
	const sample = `
# macOS /etc/resolv.conf
search local
nameserver 192.168.1.1
nameserver 127.0.0.53
nameserver ::1
nameserver 2001:4860:4860::8888
nameserver 8.8.8.8 # google
nameserver 1.1.1.1; cloudflare
nameserver 8.8.8.8
nameserver 9.9.9.9
nameserver 223.5.5.5
nameserver 114.114.114.114
`
	got := ParseResolvConfIPv4(sample, 4)
	want := []string{"8.8.8.8", "1.1.1.1", "9.9.9.9", "223.5.5.5"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i].String() != w {
			t.Fatalf("got[%d] = %s, want %s", i, got[i], w)
		}
	}
}
