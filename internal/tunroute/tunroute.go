// Package tunroute computes disjoint IPv4 CIDR routes for public-unicast TUN
// capture without touching the host's default 0.0.0.0/0 route or adding routes
// onto physical interfaces.
package tunroute

import (
	"cmp"
	"encoding/binary"
	"net/netip"
	"slices"
	"strings"
)

// MaxExtraExcludes bounds caller-supplied exclusions (upstream, gateway, local
// public subnets, system DNS) so the resulting TUN route table stays compact.
const MaxExtraExcludes = 16

var specialExcludes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "this" network (RFC 1122)
	netip.MustParsePrefix("10.0.0.0/8"),     // RFC 1918 private LAN
	netip.MustParsePrefix("100.64.0.0/10"),  // RFC 6598 CGNAT / Tailscale
	netip.MustParsePrefix("127.0.0.0/8"),    // loopback
	netip.MustParsePrefix("169.254.0.0/16"), // link-local
	netip.MustParsePrefix("172.16.0.0/12"),  // RFC 1918 private LAN
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
	netip.MustParsePrefix("192.168.0.0/16"), // RFC 1918 private LAN
	netip.MustParsePrefix("198.18.0.0/15"),  // benchmarking / local TUN peers
	netip.MustParsePrefix("224.0.0.0/4"),    // multicast
	netip.MustParsePrefix("240.0.0.0/4"),    // reserved + limited broadcast
}

// SpecialExcludes returns a copy of the non-public IPv4 prefixes always
// excluded from all-public-IPv4 TUN routing.
func SpecialExcludes() []netip.Prefix {
	return append([]netip.Prefix(nil), specialExcludes...)
}

// IsPublicUnicastIPv4 reports whether ip is a plain IPv4 address eligible for
// all-public-IPv4 capture (excludes loopback, link-local, RFC 1918 private
// LAN, CGNAT, 198.18/15, multicast, 0/8, and 240/4; retains RFC 5737 TEST-NET
// ranges for controlled verification).
func IsPublicUnicastIPv4(ip netip.Addr) bool {
	if !ip.IsValid() || !ip.Is4() {
		return false
	}
	for _, p := range specialExcludes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// IsPublicUnicastIPv4Bytes checks a 4-byte IPv4 literal.
func IsPublicUnicastIPv4Bytes(raw [4]byte) bool {
	return IsPublicUnicastIPv4(netip.AddrFrom4(raw))
}

type ipRange struct {
	start uint32
	end   uint32 // inclusive
}

func prefixToRange(p netip.Prefix) (ipRange, bool) {
	if !p.IsValid() || !p.Addr().Is4() || p.Bits() < 0 || p.Bits() > 32 {
		return ipRange{}, false
	}
	p = p.Masked()
	raw := p.Addr().As4()
	start := binary.BigEndian.Uint32(raw[:])
	var mask uint32
	if p.Bits() > 0 {
		mask = ^uint32(0) << (32 - p.Bits())
	}
	end := start | ^mask
	return ipRange{start: start, end: end}, true
}

func addrFromU32(v uint32) netip.Addr {
	var raw [4]byte
	binary.BigEndian.PutUint32(raw[:], v)
	return netip.AddrFrom4(raw)
}

func mergeRanges(in []ipRange) []ipRange {
	if len(in) == 0 {
		return nil
	}
	slices.SortFunc(in, func(a, b ipRange) int {
		if c := cmp.Compare(a.start, b.start); c != 0 {
			return c
		}
		return cmp.Compare(a.end, b.end)
	})
	out := make([]ipRange, 0, len(in))
	cur := in[0]
	for _, r := range in[1:] {
		if uint64(r.start) <= uint64(cur.end)+1 {
			if r.end > cur.end {
				cur.end = r.end
			}
			continue
		}
		out = append(out, cur)
		cur = r
	}
	out = append(out, cur)
	return out
}

func rangeToPrefixes(r ipRange) []netip.Prefix {
	var out []netip.Prefix
	cur := uint64(r.start)
	end := uint64(r.end)
	for cur <= end {
		// Never emit /0 so the host's default route is never replaced.
		maxStep := uint64(1) << 31
		for maxStep > 1 {
			if cur%maxStep == 0 && cur+maxStep-1 <= end {
				break
			}
			maxStep >>= 1
		}
		bits := 32
		for s := maxStep; s > 1; s >>= 1 {
			bits--
		}
		out = append(out, netip.PrefixFrom(addrFromU32(uint32(cur)), bits))
		cur += maxStep
	}
	return out
}

// PublicIPv4Routes returns sorted, disjoint IPv4 prefixes (each with prefix
// length >= 1) covering all public unicast IPv4 space minus specialExcludes
// and any valid IPv4 prefixes in extraExcludes (capped at MaxExtraExcludes).
func PublicIPv4Routes(extraExcludes []netip.Prefix) []netip.Prefix {
	excluded := make([]ipRange, 0, len(specialExcludes)+min(len(extraExcludes), MaxExtraExcludes))
	for _, p := range specialExcludes {
		if r, ok := prefixToRange(p); ok {
			excluded = append(excluded, r)
		}
	}
	added := 0
	for _, p := range extraExcludes {
		if added >= MaxExtraExcludes {
			break
		}
		if !p.IsValid() || !p.Addr().Is4() || p.Bits() <= 0 || p.Bits() > 32 {
			continue
		}
		if r, ok := prefixToRange(p); ok {
			excluded = append(excluded, r)
			added++
		}
	}
	merged := mergeRanges(excluded)

	var out []netip.Prefix
	cursor := uint64(0)
	const maxIPv4 = uint64(0xffffffff)
	for _, ex := range merged {
		if cursor < uint64(ex.start) {
			out = append(out, rangeToPrefixes(ipRange{start: uint32(cursor), end: ex.start - 1})...)
		}
		if uint64(ex.end) >= maxIPv4 {
			cursor = maxIPv4 + 1
			break
		}
		if next := uint64(ex.end) + 1; next > cursor {
			cursor = next
		}
	}
	if cursor <= maxIPv4 {
		out = append(out, rangeToPrefixes(ipRange{start: uint32(cursor), end: uint32(maxIPv4)})...)
	}
	return out
}

// ProbePublicIPv4 returns an IPv4 address contained in routes that can be used
// to verify kernel route selection after installing the TUN prefix table.
func ProbePublicIPv4(routes []netip.Prefix) (netip.Addr, bool) {
	// Prefer well-known RFC 5737 TEST-NET addresses if covered.
	for _, candidate := range []netip.Addr{
		netip.MustParseAddr("192.0.2.1"),
		netip.MustParseAddr("198.51.100.1"),
		netip.MustParseAddr("203.0.113.1"),
	} {
		for _, r := range routes {
			if r.Contains(candidate) {
				return candidate, true
			}
		}
	}
	for _, r := range routes {
		if r.IsValid() && r.Addr().Is4() && IsPublicUnicastIPv4(r.Addr()) {
			return r.Addr(), true
		}
	}
	return netip.Addr{}, false
}

// ParseResolvConfIPv4 extracts up to maxCount distinct public unicast IPv4
// nameserver addresses from /etc/resolv.conf text. Private/loopback resolvers
// are omitted because they are already excluded by SpecialExcludes.
func ParseResolvConfIPv4(content string, maxCount int) []netip.Addr {
	if maxCount <= 0 {
		return nil
	}
	var out []netip.Addr
	for line := range strings.SplitSeq(content, "\n") {
		if idx := strings.IndexAny(line, "#;"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		ip, err := netip.ParseAddr(fields[1])
		if err != nil || !IsPublicUnicastIPv4(ip) {
			continue
		}
		if !slices.Contains(out, ip) {
			out = append(out, ip)
			if len(out) >= maxCount {
				break
			}
		}
	}
	return out
}
