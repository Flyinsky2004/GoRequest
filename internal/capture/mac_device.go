//go:build darwin

package capture

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"

	"gorequest/internal/tunroute"
)

func init() { registerDevice(openMacDevice) }

type macDevice struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	cleanup error // published by close(done)

	file           *os.File
	tun, egress    net.Interface
	allPublic      bool
	target, source [4]byte
	hasUpstream    bool
	upstream       [4]byte
	direct         bool

	sink *diagSink

	open            atomic.Bool
	healthChecks    atomic.Uint64
	healthRetries   atomic.Uint64
	packetsRead     atomic.Uint64
	packetsNonIPv4  atomic.Uint64
	packetsFiltered atomic.Uint64
	readZeroIgnored atomic.Uint64
	packetsWritten  atomic.Uint64
	writeDropNoBufs atomic.Uint64

	diagMu        sync.Mutex
	lastHealth    string
	lastErrStage  DiagStage
	lastErrDetail string
	cleanupDetail string

	// Test-only hooks; nil / zero in production.
	healthFn   func() (string, bool)
	retryDelay time.Duration
}

func (d *macDevice) setHealth(detail string) {
	token := sanitizeDiagToken(detail)
	d.diagMu.Lock()
	d.lastHealth = token
	d.diagMu.Unlock()
}

func (d *macDevice) recordDiagError(stage DiagStage, err error, detail string) {
	token := sanitizeDiagToken(detail)
	d.diagMu.Lock()
	if d.lastErrDetail == "" {
		d.lastErrStage = stage
		d.lastErrDetail = token
	}
	d.diagMu.Unlock()
	if d.sink != nil {
		d.sink.recordFault(stage, err, token)
	}
}

func (d *macDevice) setCleanupDetail(detail string) {
	token := sanitizeDiagToken(detail)
	d.diagMu.Lock()
	if d.cleanupDetail == "" {
		d.cleanupDetail = token
	}
	d.diagMu.Unlock()
}

func (d *macDevice) deviceDiag() DeviceDiag {
	d.diagMu.Lock()
	lastHealth := d.lastHealth
	if lastHealth == "" {
		lastHealth = "unchecked"
	}
	lastErrStage := d.lastErrStage
	if lastErrStage == "" {
		lastErrStage = StageIdle
	}
	lastErrDetail := d.lastErrDetail
	if lastErrDetail == "" {
		lastErrDetail = "none"
	}
	cleanupDetail := d.cleanupDetail
	if cleanupDetail == "" {
		cleanupDetail = "none"
	}
	d.diagMu.Unlock()

	return DeviceDiag{
		Kind:             "utun",
		MTU:              d.tun.MTU,
		Open:             d.open.Load(),
		HealthChecks:     d.healthChecks.Load(),
		HealthRetries:    d.healthRetries.Load(),
		LastHealth:       lastHealth,
		PacketsRead:      d.packetsRead.Load(),
		PacketsNonIPv4:   d.packetsNonIPv4.Load(),
		PacketsFiltered:  d.packetsFiltered.Load(),
		ReadZeroIgnored:  d.readZeroIgnored.Load(),
		PacketsWritten:   d.packetsWritten.Load(),
		WriteDropsNoBufs: d.writeDropNoBufs.Load(),
		LastErrorStage:   lastErrStage,
		LastErrorDetail:  lastErrDetail,
		CleanupDetail:    cleanupDetail,
	}
}

func openMacDevice(ctx context.Context, cfg Config) (Device, error) {
	sink := diagSinkFromContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Mode != ModeTUN {
		sink.recordOpenDetail("mac_open_mode")
		return nil, ErrMode
	}
	if err := cfg.Validate(); err != nil {
		sink.recordOpenDetail("mac_open_validate")
		return nil, err
	}
	allPublic := cfg.EffectiveScope() == ScopeAllPublicIPv4
	var target [4]byte
	if !allPublic {
		target = netip.MustParseAddr(cfg.TargetIPv4).As4()
	}
	upstream, hasUpstream := cfg.UpstreamIPv4()
	authUpstream := upstream
	if hasUpstream && netip.AddrFrom4(upstream).IsLoopback() {
		authUpstream = [4]byte{}
	}
	spec := macAuthSpec{
		allPublic:       allPublic,
		target:          target,
		upstream:        authUpstream,
		bypassSystemDNS: cfg.BypassSystemDNS(),
	}
	fd, original, err := macAuthorizeSpec(ctx, spec, sink)
	if err != nil {
		return nil, err
	}
	// UTUN_OPT_IFNAME on SYSPROTO_CONTROL. Only trust the name returned
	// by the received kernel socket, never a pathname or helper-supplied name.
	name, err := unix.GetsockoptString(fd, 2, 2)
	f := os.NewFile(uintptr(fd), "utun")
	if err != nil || !strings.HasPrefix(name, "utun") {
		sink.recordOpenDetail("mac_open_ifname")
		if f.Close() != nil {
			return nil, ErrCleanup
		}
		return nil, ErrComponent
	}
	if f.SetDeadline(time.Time{}) != nil {
		sink.recordOpenDetail("mac_open_poller")
		if f.Close() != nil {
			return nil, ErrCleanup
		}
		return nil, ErrComponent
	}
	tun, err := net.InterfaceByName(name)
	if err != nil {
		sink.recordOpenDetail("mac_open_iface")
		if f.Close() != nil {
			return nil, ErrCleanup
		}
		return nil, ErrDeviceUnavailable
	}
	d := &macDevice{
		file:        f,
		tun:         *tun,
		allPublic:   allPublic,
		target:      target,
		hasUpstream: hasUpstream,
		upstream:    upstream,
		direct:      cfg.Exit == Direct,
		done:        make(chan struct{}),
		sink:        sink,
	}
	d.open.Store(true)
	d.source = original.source
	out, err := net.InterfaceByIndex(original.index)
	if err != nil || original.index == tun.Index || !strings.HasPrefix(out.Name, "en") ||
		tun.Flags&net.FlagPointToPoint == 0 || tun.MTU < 68 || tun.MTU > 65535 {
		sink.recordOpenDetail("mac_open_egress")
		return nil, d.release(ErrConflict)
	}
	d.egress = *out
	if detail := d.checkHealth(ctx); detail != "ok" {
		sink.recordOpenDetail("mac_open_healthy_" + detail)
		return nil, d.release(ErrConflict)
	}
	if err := ctx.Err(); err != nil {
		return nil, d.release(err)
	}
	d.ctx, d.cancel = context.WithCancel(ctx)
	go d.monitor()
	return d, nil
}

func macTransientSysctlErr(err error) bool {
	return errors.Is(err, unix.ENOMEM) || errors.Is(err, unix.ENOBUFS)
}

func macCheckLink(saved net.Interface, isTun bool) (string, bool) {
	prefix := "egress_"
	if isTun {
		prefix = "tun_"
	}
	live, err := net.InterfaceByIndex(saved.Index)
	if err != nil {
		if macTransientSysctlErr(err) {
			return "iflist_err", true
		}
		return prefix + "missing", false
	}
	if live.Name != saved.Name || !bytes.Equal(live.HardwareAddr, saved.HardwareAddr) {
		return prefix + "changed", false
	}
	if live.Flags&(net.FlagUp|net.FlagRunning) != net.FlagUp|net.FlagRunning {
		return prefix + "down", false
	}
	if live.MTU != saved.MTU {
		return prefix + "mtu", false
	}
	return "ok", false
}

func macLinkUp(saved net.Interface) bool {
	detail, _ := macCheckLink(saved, false)
	return detail == "ok"
}

func (d *macDevice) acceptsRemote(addr [4]byte) bool {
	if !d.allPublic {
		return addr == d.target
	}
	if d.hasUpstream && addr == d.upstream {
		return false
	}
	return tunroute.IsPublicUnicastIPv4Bytes(addr)
}

// Check only unscoped routes owned by this utun interface. A replacement by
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
		if !ok || m.Index != d.tun.Index || m.Flags&unix.RTF_IFSCOPE != 0 {
			continue
		}
		if d.allPublic {
			if m.Flags&unix.RTF_HOST == 0 {
				return true, nil
			}
			continue
		}
		if m.Flags&unix.RTF_HOST == 0 {
			continue
		}
		if dst, ok := m.Addrs[unix.RTAX_DST].(*route.Inet4Addr); ok && dst.IP == d.target {
			return true, nil
		}
	}
	return false, nil
}

func (d *macDevice) checkHealthOnce() (string, bool) {
	if detail, transient := macCheckLink(d.tun, true); detail != "ok" {
		return detail, transient
	}
	if detail, transient := macCheckLink(d.egress, false); detail != "ok" {
		return detail, transient
	}
	addrs, err := d.egress.Addrs()
	if err != nil {
		if macTransientSysctlErr(err) {
			return "iflist_err", true
		}
		return "egress_addrs_err", true
	}
	hasSource := false
	for _, addr := range addrs {
		if ip, ok := addr.(*net.IPNet); ok && ip.IP.Equal(net.IP(d.source[:])) {
			hasSource = true
			break
		}
	}
	if !hasSource {
		return "source_missing", false
	}
	present, err := d.peerRoute()
	if err != nil {
		return "route_rib_err", true
	}
	if !present {
		return "route_missing", false
	}
	return "ok", false
}

// checkHealth verifies tunnel, egress, local IP, and peer route health.
// Transient sysctl/RIB buffer errors (e.g., ENOMEM/ENOBUFS during network
// churn) are retried briefly before declaring the device unhealthy.
func (d *macDevice) checkHealth(ctx context.Context) string {
	d.healthChecks.Add(1)
	probe := d.checkHealthOnce
	if d.healthFn != nil {
		probe = d.healthFn
	}
	delay := d.retryDelay
	if delay <= 0 {
		delay = 30 * time.Millisecond
	}
	const maxAttempts = 3
	var detail string
	var transient bool
	for attempt := 0; attempt < maxAttempts; attempt++ {
		detail, transient = probe()
		if detail == "ok" || !transient || attempt == maxAttempts-1 {
			break
		}
		d.healthRetries.Add(1)
		if ctx != nil {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				d.setHealth(detail)
				return detail
			case <-timer.C:
			}
		} else {
			time.Sleep(delay)
		}
	}
	d.setHealth(detail)
	return detail
}

func (d *macDevice) healthy() bool {
	return d.checkHealth(d.ctx) == "ok"
}

func (d *macDevice) monitor() {
	defer close(d.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-d.ctx.Done():
		case <-tick.C:
			detail := d.checkHealth(d.ctx)
			if detail == "ok" {
				continue
			}
			if d.ctx.Err() == nil {
				d.recordDiagError(StageDeviceMonitor, ErrService, "mac_monitor_"+detail)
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
	d.open.Store(false)
	if d.file.Close() != nil {
		d.setCleanupDetail("mac_close_file_err")
		return ErrCleanup
	}
	// Detach may be asynchronous. Observe only, never delete by prefix.
	var lastErr error
	for deadline := time.Now().Add(time.Second); ; {
		present, err := d.peerRoute()
		if err == nil && !present {
			return cause
		}
		lastErr = err
		if time.Now().After(deadline) {
			if lastErr != nil {
				d.setCleanupDetail("mac_route_check_err")
			} else {
				d.setCleanupDetail("mac_route_detach_timeout")
			}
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
	ip, err := netip.ParseAddr(host)
	if !d.direct || !ok || err != nil || !ip.Is4() || !d.acceptsRemote(ip.As4()) || (network != "tcp4" && network != "udp4") {
		return nil, ErrTarget
	}
	return d.dialBound(parent, network, address)
}

func (d *macDevice) DialUpstream(parent context.Context, address string) (net.Conn, error) {
	host, _, ok := endpoint(address)
	ip, err := netip.ParseAddr(host)
	if d.direct || !d.allPublic || !d.hasUpstream || !ok || err != nil || !ip.Is4() || ip.As4() != d.upstream || ip.IsLoopback() {
		return nil, ErrTarget
	}
	return d.dialBound(parent, "tcp4", address)
}

func (d *macDevice) dialBound(parent context.Context, network, address string) (net.Conn, error) {
	if d.ctx.Err() != nil {
		return nil, ErrDial
	}
	if detail := d.checkHealth(d.ctx); detail != "ok" {
		if d.ctx.Err() == nil {
			d.recordDiagError(StageDeviceDial, ErrService, "mac_dial_"+detail)
		}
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
