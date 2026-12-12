//go:build darwin

package capture

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func init() { registerDevice(openMacDevice) }

type macDevice struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	cleanup error // published by close(done)

	file           *os.File
	tun, egress    net.Interface
	target, source [4]byte
	direct         bool
}

func openMacDevice(ctx context.Context, cfg Config) (Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Mode != ModeTUN {
		return nil, ErrMode
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	target := netip.MustParseAddr(cfg.TargetIPv4).As4()
	fd, original, err := macAuthorize(ctx, target)
	if err != nil {
		return nil, err
	}
	// UTUN_OPT_IFNAME on SYSPROTO_CONTROL. Only trust the name returned
	// by the received kernel socket, never a pathname or helper-supplied name.
	name, err := unix.GetsockoptString(fd, 2, 2)
	f := os.NewFile(uintptr(fd), "utun")
	if err != nil || !strings.HasPrefix(name, "utun") || f.SetDeadline(time.Time{}) != nil {
		if f.Close() != nil {
			return nil, ErrCleanup
		}
		return nil, ErrComponent
	}
	tun, err := net.InterfaceByName(name)
	if err != nil {
		if f.Close() != nil {
			return nil, ErrCleanup
		}
		return nil, ErrDeviceUnavailable
	}
	d := &macDevice{file: f, tun: *tun, target: target, direct: cfg.Exit == Direct, done: make(chan struct{})}
	d.source = original.source
	out, err := net.InterfaceByIndex(original.index)
	if err != nil || original.index == tun.Index || !strings.HasPrefix(out.Name, "en") ||
		tun.Flags&net.FlagPointToPoint == 0 || tun.MTU < 68 || tun.MTU > 65535 {
		return nil, d.release(ErrConflict)
	}
	d.egress = *out
	if !d.healthy() {
		return nil, d.release(ErrConflict)
	}
	if err := ctx.Err(); err != nil {
		return nil, d.release(err)
	}
	d.ctx, d.cancel = context.WithCancel(ctx)
	go d.monitor()
	return d, nil
}

func macLinkUp(saved net.Interface) bool {
	live, err := net.InterfaceByIndex(saved.Index)
	return err == nil && live.Name == saved.Name && bytes.Equal(live.HardwareAddr, saved.HardwareAddr) &&
		live.Flags&(net.FlagUp|net.FlagRunning) == net.FlagUp|net.FlagRunning && live.MTU == saved.MTU
}

// Check only the unscoped peer route of this interface. A replacement by
// somebody else must never cause us to issue a route delete.
func (d *macDevice) peerRoute() (bool, error) {
	b, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return false, err
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, b)
	if err != nil {
		return false, err
	}
	for _, msg := range msgs {
		m, ok := msg.(*route.RouteMessage)
		if !ok || m.Index != d.tun.Index || m.Flags&unix.RTF_HOST == 0 || m.Flags&unix.RTF_IFSCOPE != 0 {
			continue
		}
		if dst, ok := m.Addrs[unix.RTAX_DST].(*route.Inet4Addr); ok && dst.IP == d.target {
			return true, nil
		}
	}
	return false, nil
}

func (d *macDevice) healthy() bool {
	if !macLinkUp(d.tun) || !macLinkUp(d.egress) {
		return false
	}
	addrs, err := d.egress.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if ip, ok := addr.(*net.IPNet); ok && ip.IP.Equal(net.IP(d.source[:])) {
			present, err := d.peerRoute()
			return err == nil && present
		}
	}
	return false
}

func (d *macDevice) monitor() {
	defer close(d.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-d.ctx.Done():
		case <-tick.C:
			if d.healthy() {
				continue
			}
			d.cancel()
		}
		// Closing the pollable socket wakes the stack's blocking read,
		// including when link loss occurs without any packets in flight.
		d.cleanup = d.release(nil)
		return
	}
}

func (d *macDevice) release(cause error) error {
	if d.file.Close() != nil {
		return ErrCleanup
	}
	// Detach may be asynchronous. Observe only, never delete by prefix.
	for deadline := time.Now().Add(time.Second); ; {
		if present, err := d.peerRoute(); err == nil && !present {
			return cause
		}
		if time.Now().After(deadline) {
			return ErrCleanup
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (d *macDevice) Close() error {
	d.cancel()
	<-d.done
	return d.cleanup
}

func (d *macDevice) DialContext(parent context.Context, network, address string) (net.Conn, error) {
	host, _, ok := endpoint(address)
	if !d.direct || !ok || host != netip.AddrFrom4(d.target).String() || (network != "tcp4" && network != "udp4") {
		return nil, ErrTarget
	}
	if d.ctx.Err() != nil || !d.healthy() {
		d.cancel()
		return nil, ErrDial
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(d.ctx, cancel)
	defer stop()
	dialer := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
		var bindErr error
		if err := raw.Control(func(fd uintptr) {
			bindErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, d.egress.Index)
		}); err != nil {
			return err
		}
		return bindErr
	}}
	if network == "tcp4" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.IP(d.source[:])}
	} else {
		dialer.LocalAddr = &net.UDPAddr{IP: net.IP(d.source[:])}
	}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, ErrDial
	}
	if ctx.Err() != nil || d.ctx.Err() != nil || !macLinkUp(d.egress) {
		conn.Close()
		return nil, ErrDial
	}
	return conn, nil
}
