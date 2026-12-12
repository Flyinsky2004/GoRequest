// Package capture coordinates explicit loopback proxy and single-host IPv4 capture.
package capture

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

type Mode string
type Exit string

const (
	ModeProxy Mode = "proxy"
	ModeTUN   Mode = "tun"

	Direct    Exit = "direct"
	HTTPProxy Exit = "http"
	SOCKS5    Exit = "socks5"
)

type Config struct {
	Mode       Mode
	ListenPort int
	TargetIPv4 string
	Exit       Exit
	Upstream   string
}

var (
	ErrMode     = errors.New("invalid capture mode")
	ErrListen   = errors.New("invalid loopback listener")
	ErrTarget   = errors.New("invalid capture target")
	ErrExit     = errors.New("invalid capture exit")
	ErrUpstream = errors.New("invalid upstream address")
	ErrLoop     = errors.New("capture loop blocked")
)

func (c Config) ListenAddr() string {
	if c.Mode != ModeProxy {
		return ""
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(c.ListenPort))
}

func (c Config) Validate() error {
	switch c.Mode {
	case ModeProxy:
		if c.ListenPort < 1 || c.ListenPort > 65535 || c.TargetIPv4 != "" {
			return ErrListen
		}
	case ModeTUN:
		ip, err := netip.ParseAddr(c.TargetIPv4)
		if c.ListenPort != 0 || err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.As4()[0] == 0 || ip.As4()[0] >= 240 {
			return ErrTarget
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
			if host == c.TargetIPv4 {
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
