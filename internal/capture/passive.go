package capture

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"runtime"
	"sort"
	"sync"
)

// PassiveInterface describes one interface that ModePassive can observe. The
// index is Go's net.Interface.Index and is the only value frozen into Config.
type PassiveInterface struct {
	Index int
	Name  string
	IPv4  []string
}

// PassiveInterfaces enumerates host interfaces that can carry local IPv4
// TCP/UDP traffic: they are up, not loopback, not point-to-point, expose at
// least one IPv4 address and, on Darwin, follow the en<number> naming.
func PassiveInterfaces() []PassiveInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]PassiveInterface, 0, len(ifaces))
	for i := range ifaces {
		iface := &ifaces[i]
		if !passiveInterfaceEligible(iface) {
			continue
		}
		addrs := passiveIPv4Addrs(iface)
		if len(addrs) == 0 {
			continue
		}
		out = append(out, PassiveInterface{Index: iface.Index, Name: iface.Name, IPv4: addrs})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

func passiveInterfaceEligible(iface *net.Interface) bool {
	if iface == nil || iface.Index <= 0 || iface.Name == "" {
		return false
	}
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 {
		return false
	}
	if runtime.GOOS == "darwin" {
		return passiveDarwinEnName(iface.Name)
	}
	return true
}

// passiveDarwinEnName accepts only en followed by decimal digits. Darwin's
// other interfaces (utun, gif, awdl, llw, bridge, …) never carry the ordinary
// Ethernet/Wi-Fi host traffic this mode observes.
func passiveDarwinEnName(name string) bool {
	if len(name) < 3 || name[0] != 'e' || name[1] != 'n' {
		return false
	}
	for i := 2; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

// passiveIPv4Addrs returns the sorted IPv4 address literals of one interface.
func passiveIPv4Addrs(iface *net.Interface) []string {
	if iface == nil {
		return nil
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil
	}
	set := make(map[netip.Addr]struct{})
	for _, a := range addrs {
		addr, ok := passiveAddrOf(a)
		if !ok {
			continue
		}
		set[addr] = struct{}{}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for addr := range set {
		out = append(out, addr.String())
	}
	sort.Strings(out)
	return out
}

func passiveAddrOf(a net.Addr) (netip.Addr, bool) {
	switch v := a.(type) {
	case *net.IPNet:
		return passiveNetIP(v.IP)
	case *net.IPAddr:
		return passiveNetIP(v.IP)
	default:
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			if p.Addr().Is4() {
				return netip.AddrFrom4(p.Addr().As4()), true
			}
			return netip.Addr{}, false
		}
		if ip, err := netip.ParseAddr(a.String()); err == nil && ip.Is4() {
			return netip.AddrFrom4(ip.As4()), true
		}
		return netip.Addr{}, false
	}
}

func passiveNetIP(ip net.IP) (netip.Addr, bool) {
	ip4 := ip.To4()
	if ip4 == nil || ip.IsUnspecified() {
		return netip.Addr{}, false
	}
	return netip.AddrFrom4([4]byte(ip4)), true
}

// passiveInterfaceAddrs re-checks the selected interface and its local IPv4
// addresses when the session opens. A vanished or unusable selection fails;
// there is no silent fallback to another interface.
func passiveInterfaceAddrs(index int) ([]netip.Addr, error) {
	iface, err := net.InterfaceByIndex(index)
	if err != nil || !passiveInterfaceEligible(iface) {
		return nil, ErrDeviceUnavailable
	}
	literals := passiveIPv4Addrs(iface)
	if len(literals) == 0 {
		return nil, ErrDeviceUnavailable
	}
	addrs := make([]netip.Addr, 0, len(literals))
	for _, lit := range literals {
		addr, err := netip.ParseAddr(lit)
		if err != nil {
			continue
		}
		addrs = append(addrs, addr)
	}
	if len(addrs) == 0 {
		return nil, ErrDeviceUnavailable
	}
	return addrs, nil
}

// openPassiveSession re-checks the selected interface, builds the local flow
// tracker and opens the platform source (openPassiveSource: M on Darwin, W on
// Windows, an unsupported stub elsewhere). The source binds the interface
// before returning; emit runs synchronously on one goroutine only during
// Serve and borrows the frame memory until it returns.
func openPassiveSession(ctx context.Context, s *Session) (Service, error) {
	if s == nil {
		return nil, ErrDeviceUnavailable
	}
	cfg := s.cfg
	if cfg.InterfaceIndex < 1 {
		return nil, ErrInterface
	}
	local, err := passiveInterfaceAddrs(cfg.InterfaceIndex)
	if err != nil {
		return nil, err
	}
	target, hasTarget := cfg.PassiveTargetIP()
	runner := newPassiveRunner(s, local, target, hasTarget)
	source, err := openPassiveSource(ctx, cfg.InterfaceIndex, runner.handleFrame)
	if err != nil {
		return nil, passiveSessionOpenError(err)
	}
	if source == nil {
		return nil, ErrDeviceUnavailable
	}
	return &passiveSessionService{source: source, runner: runner}, nil
}

// passiveSessionOpenError keeps only the fixed capture sentinels the platform
// contract allows and never publishes raw OS or driver text.
func passiveSessionOpenError(err error) error {
	if err == nil {
		return nil
	}
	for _, safe := range []error{
		ErrPermission, ErrComponent, ErrDeviceUnavailable, ErrConflict, ErrCleanup,
		context.Canceled, context.DeadlineExceeded,
	} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return ErrDeviceUnavailable
}

// passiveSessionService owns the platform source and the local flow tracker.
type passiveSessionService struct {
	source Service
	runner *passiveRunner
	once   sync.Once
	err    error
}

func (p *passiveSessionService) Serve(ctx context.Context) error {
	if p == nil || p.source == nil || p.runner == nil {
		return ErrService
	}
	p.runner.startSweep(ctx)
	err := p.source.Serve(ctx)
	p.runner.stopSweep()
	if err == nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Close is idempotent, safe before Serve, and finishes every tracked flow so
// Session cleanup can join its workers. The source contract guarantees no
// emit call after Close returns.
func (p *passiveSessionService) Close() error {
	if p == nil {
		return nil
	}
	p.once.Do(func() {
		if p.source != nil {
			p.err = p.source.Close()
		}
		if p.runner != nil {
			p.runner.close()
		}
	})
	return p.err
}
