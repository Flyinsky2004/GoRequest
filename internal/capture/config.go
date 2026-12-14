// Package capture coordinates explicit loopback proxy and scoped IPv4 TUN capture.
package capture

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"gorequest/internal/tunroute"
)

type Mode string
type Scope string
type Exit string

const (
	ModeProxy Mode = "proxy"
	ModeTUN   Mode = "tun"
	// ModePassive observes one host interface's IPv4 TCP/UDP without routing,
	// proxying or dialing: it includes LAN and gateway peers and never rewrites
	// traffic.
	ModePassive Mode = "passive"

	// ScopeSingleIPv4 routes only Config.TargetIPv4 (default for ModeTUN when empty).
	ScopeSingleIPv4 Scope = "single_ipv4"
	// ScopeAllPublicIPv4 routes public unicast IPv4 traffic via disjoint TUN
	// prefixes while preserving the host default route and excluding loopback,
	// private LAN/CGNAT, gateway, upstream, and (under proxy exit) system DNS.
	ScopeAllPublicIPv4 Scope = "all_public_ipv4"

	Direct    Exit = "direct"
	HTTPProxy Exit = "http"
	SOCKS5    Exit = "socks5"
)

type Config struct {
	Mode       Mode
	Scope      Scope
	ListenPort int
	// InterfaceIndex is the Go net.Interface.Index observed by ModePassive.
	// Every other mode requires it to be zero.
	InterfaceIndex int
	TargetIPv4     string
	Exit           Exit
	Upstream       string
}

var (
	ErrMode      = errors.New("invalid capture mode")
	ErrListen    = errors.New("invalid loopback listener")
	ErrTarget    = errors.New("invalid capture target")
	ErrExit      = errors.New("invalid capture exit")
	ErrUpstream  = errors.New("invalid upstream address")
	ErrLoop      = errors.New("capture loop blocked")
	ErrInterface = errors.New("invalid capture interface")
)

// EffectiveScope returns the resolved TUN scope (defaulting empty to
// ScopeSingleIPv4 for backward compatibility) and "" for ModeProxy.
func (c Config) EffectiveScope() Scope {
	if c.Mode != ModeTUN {
		return ""
	}
	if c.Scope == "" {
		return ScopeSingleIPv4
	}
	return c.Scope
}

// BypassSystemDNS reports whether system IPv4 DNS resolvers should bypass the
// TUN routes (enabled for all-public-IPv4 TUN under HTTP/SOCKS5 proxy egress
// so host UDP/53 name resolution keeps working while non-DNS UDP stays blocked).
func (c Config) BypassSystemDNS() bool {
	return c.Mode == ModeTUN && c.EffectiveScope() == ScopeAllPublicIPv4 && c.Exit != Direct
}

// UpstreamIPv4 returns the parsed IPv4 literal of Config.Upstream when present.
func (c Config) UpstreamIPv4() ([4]byte, bool) {
	if c.Upstream == "" {
		return [4]byte{}, false
	}
	host, _, ok := endpoint(c.Upstream)
	if !ok {
		return [4]byte{}, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() {
		return [4]byte{}, false
	}
	return ip.As4(), true
}

// PassiveTargetIP returns the optional passive-mode target filter. An empty
// target means every remote peer of the selected interface is observed.
func (c Config) PassiveTargetIP() (netip.Addr, bool) {
	if c.Mode != ModePassive || c.TargetIPv4 == "" {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(c.TargetIPv4)
	if err != nil || !ip.Is4() {
		return netip.Addr{}, false
	}
	return netip.AddrFrom4(ip.As4()), true
}

func (c Config) ListenAddr() string {
	if c.Mode != ModeProxy {
		return ""
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(c.ListenPort))
}

func (c Config) Validate() error {
	switch c.Mode {
	case ModeProxy:
		if c.InterfaceIndex != 0 {
			return ErrInterface
		}
		if c.ListenPort < 1 || c.ListenPort > 65535 || c.TargetIPv4 != "" || c.Scope != "" {
			return ErrListen
		}
	case ModeTUN:
		if c.InterfaceIndex != 0 {
			return ErrInterface
		}
		if c.ListenPort != 0 {
			return ErrTarget
		}
		switch c.EffectiveScope() {
		case ScopeSingleIPv4:
			ip, err := netip.ParseAddr(c.TargetIPv4)
			if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.As4()[0] == 0 || ip.As4()[0] >= 240 {
				return ErrTarget
			}
		case ScopeAllPublicIPv4:
			if c.TargetIPv4 != "" {
				return ErrTarget
			}
		default:
			return ErrTarget
		}
	case ModePassive:
		if c.InterfaceIndex < 1 {
			return ErrInterface
		}
		// Passive observation never proxies, routes, listens or changes scope;
		// Direct is only a compatibility placeholder for its egress field.
		if c.ListenPort != 0 || c.Scope != "" || c.Exit != Direct {
			return ErrMode
		}
		if c.TargetIPv4 != "" {
			// An optional target filter may be any unicast IPv4 host, including
			// private LAN peers and the gateway.
			ip, err := netip.ParseAddr(c.TargetIPv4)
			if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.As4()[0] == 0 || ip.As4()[0] >= 240 {
				return ErrTarget
			}
		}
	default:
		return ErrMode
	}

	switch c.Exit {
	case Direct:
		if c.Upstream != "" {
			return ErrUpstream
		}
	case HTTPProxy, SOCKS5:
		host, port, ok := endpoint(c.Upstream)
		if !ok {
			return ErrUpstream
		}
		if c.Mode == ModeTUN {
			ip, err := netip.ParseAddr(host)
			if err != nil || !ip.Is4() {
				return ErrUpstream
			}
			if c.EffectiveScope() == ScopeSingleIPv4 && host == c.TargetIPv4 {
				return ErrLoop
			}
		}
		if c.self(host, port) {
			return ErrLoop
		}
	default:
		return ErrExit
	}
	return nil
}

// Reject DNS aliases on the listener port without a racy resolve-then-dial check.
func (c Config) self(host string, port int) bool {
	if c.Mode != ModeProxy || port != c.ListenPort {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err != nil || ip.IsLoopback()
}

// Only accept host:decimal-port, never URLs, userinfo, scoped IPs or service names.
func endpoint(addr string) (string, int, bool) {
	if len(addr) > 259 {
		return "", 0, false
	}
	host, p, err := net.SplitHostPort(addr)
	port, perr := strconv.ParseUint(p, 10, 16)
	if err != nil || perr != nil || port == 0 || p[0] == '0' || host == "" || net.JoinHostPort(host, p) != addr {
		return "", 0, false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return "", 0, false
		}
		ip = ip.Unmap()
		return host, int(port), (ip.IsLoopback() || ip.IsGlobalUnicast()) &&
			(!ip.Is4() || (ip.As4()[0] != 0 && ip.As4()[0] < 240))
	}
	if len(host) > 253 {
		return "", 0, false
	}
	// Reject ambiguous numeric IPv4 spellings and malformed DNS labels.
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", 0, false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-') {
				return "", 0, false
			}
		}
	}
	last := labels[len(labels)-1]
	return host, int(port), strings.Trim(last, "0123456789") != "" && !strings.HasPrefix(strings.ToLower(last), "0x")
}

func (c Config) isUpstream(host string, port int) bool {
	if c.Upstream == "" {
		return false
	}
	other, p, ok := endpoint(c.Upstream)
	if !ok || port != p {
		return false
	}
	a, aErr := netip.ParseAddr(host)
	b, bErr := netip.ParseAddr(other)
	if aErr == nil && bErr == nil {
		return a.Unmap() == b.Unmap()
	}
	return strings.EqualFold(host, other)
}

func (c Config) isUpstreamIPv4(ip netip.Addr) bool {
	if !ip.Is4() {
		return false
	}
	up, ok := c.UpstreamIPv4()
	return ok && up == ip.As4()
}

func (c Config) acceptsTUNIPv4(ip netip.Addr) bool {
	if c.Mode != ModeTUN || !ip.Is4() {
		return false
	}
	if c.EffectiveScope() == ScopeAllPublicIPv4 {
		return tunroute.IsPublicUnicastIPv4(ip) && !c.isUpstreamIPv4(ip)
	}
	return ip.String() == c.TargetIPv4
}
