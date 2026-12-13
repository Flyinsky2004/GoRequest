//go:build darwin

package capture

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMacPolicy(t *testing.T) {
	for exe, want := range map[string]string{
		"app":                              "",
		"/app/../bin/app":                  "",
		"/opt/app":                         "/opt/gorequest-tun-mac",
		"/App Name.app/Contents/MacOS/app": "/App Name.app/Contents/Resources/gorequest-tun-mac",
	} {
		if macHelperPath(exe) != want {
			t.Fatal("unexpected helper path")
		}
	}
	for code, want := range map[int]error{1: ErrPermission, 70: ErrPermission, 71: ErrConflict, 72: ErrDeviceUnavailable, 73: ErrComponent, -1: ErrComponent} {
		if macHelperError(code) != want {
			t.Fatal("unexpected helper error")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if dev, err := openMacDevice(ctx, Config{Mode: ModeTUN, TargetIPv4: "192.0.2.1", Exit: Direct}); dev != nil || err != context.Canceled {
		t.Fatal("cancelled open should not authorize")
	}
	d := &macDevice{target: [4]byte{192, 0, 2, 1}, ctx: ctx, cancel: cancel}
	for _, tc := range []struct {
		direct           bool
		network, address string
		want             error
	}{
		{false, "tcp4", "192.0.2.1:443", ErrTarget},
		{true, "tcp", "192.0.2.1:443", ErrTarget},
		{true, "udp4", "192.0.2.2:53", ErrTarget},
		{true, "udp4", "192.0.2.1:0", ErrTarget},
		{true, "tcp4", "192.0.2.1:443", ErrDial},
	} {
		d.direct = tc.direct
		if conn, err := d.DialContext(t.Context(), tc.network, tc.address); conn != nil || err != tc.want {
			t.Fatal("dial scope or cancellation ignored")
		}
	}
}

func TestMacRejectMissingRights(t *testing.T) {
	pair, err := macSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[0])
	defer unix.Close(pair[1])
	if _, err := unix.Write(pair[1], []byte{1, 0, 1, 192, 0, 2, 2}); err != nil {
		t.Fatal(err)
	}
	if fd, _, err := macReceive(pair[0]); fd != -1 || err != ErrComponent {
		t.Fatal("accepted reply without descriptor")
	}
}

// A private datagram pair exercises the packet boundary without utun,
// authorization, route queries or host network access.
func TestMacPacketBoundary(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	var files [2]*os.File
	for i, fd := range pair {
		unix.CloseOnExec(fd)
		if err := unix.SetNonblock(fd, true); err != nil {
			t.Fatal(err)
		}
		files[i] = os.NewFile(uintptr(fd), "datagram")
		defer files[i].Close()
		if err := files[i].SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	d := &macDevice{ctx: t.Context(), tun: net.Interface{MTU: 1280}, target: [4]byte{192, 0, 2, 1}, file: files[0]}
	d.source = [4]byte{192, 0, 2, 2}
	buf := make([]byte, d.MTU())
	if _, err := d.ReadPacket(buf[1:]); err != io.ErrShortBuffer {
		t.Fatal("accepted short buffer")
	}
	frame := make([]byte, 24)
	frame[4], frame[7] = 0x45, 20
	copy(frame[16:20], d.source[:])
	copy(frame[20:], d.target[:])
	for _, af := range []uint32{unix.AF_INET6, unix.AF_INET} {
		binary.BigEndian.PutUint32(frame, af)
		frame[12] = byte(af) // distinguish the ignored packet from the expected one
		if _, err := files[1].Write(frame); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := d.ReadPacket(buf); err != nil || !bytes.Equal(buf[:n], frame[4:]) {
		t.Fatal("expected IPv4 without Darwin prefix")
	}
	if d.WritePacket(frame[4:]) != ErrTarget {
		t.Fatal("accepted foreign source")
	}
	copy(frame[16:20], d.target[:])
	copy(frame[20:], d.source[:])
	if err := d.WritePacket(frame[4:]); err != nil {
		t.Fatal(err)
	}
	if n, err := files[1].Read(buf); err != nil || !bytes.Equal(buf[:n], frame) {
		t.Fatal("incorrect Darwin frame")
	}
	for _, bad := range [][]byte{nil, frame[4:23], make([]byte, 1281)} {
		if d.WritePacket(bad) != ErrTarget {
			t.Fatal("accepted malformed packet")
		}
	}
	diag := d.deviceDiag()
	if diag.PacketsRead != 1 || diag.PacketsNonIPv4 != 1 || diag.PacketsWritten != 1 {
		t.Fatalf("unexpected mac packet counters: %+v", diag)
	}
}

func TestMacHealthRetryAndMonitorPrimaryCause(t *testing.T) {
	t.Run("transient-rib-error-recovers-on-retry", func(t *testing.T) {
		calls := 0
		d := &macDevice{
			ctx:        t.Context(),
			retryDelay: time.Millisecond,
			healthFn: func() (string, bool) {
				calls++
				if calls < 3 {
					return "route_rib_err", true
				}
				return "ok", false
			},
		}
		if got := d.checkHealth(t.Context()); got != "ok" {
			t.Fatalf("checkHealth = %q, want ok after transient retries", got)
		}
		diag := d.deviceDiag()
		if diag.HealthChecks != 1 || diag.HealthRetries != 2 || diag.LastHealth != "ok" {
			t.Fatalf("unexpected health counters: %+v", diag)
		}
	})

	t.Run("persistent-monitor-failure-records-first-cause", func(t *testing.T) {
		var gotStage DiagStage
		var gotErr error
		var gotDetail string
		sink := newDiagSink(func(stage DiagStage, err error, detail string) {
			if gotDetail == "" {
				gotStage, gotErr, gotDetail = stage, err, detail
			}
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		d := &macDevice{
			ctx:        ctx,
			cancel:     cancel,
			sink:       sink,
			retryDelay: time.Millisecond,
			healthFn: func() (string, bool) {
				return "route_missing", false
			},
		}
		if detail := d.checkHealth(ctx); detail != "route_missing" {
			t.Fatalf("detail = %q, want route_missing", detail)
		}
		d.recordDiagError(StageDeviceMonitor, ErrService, "mac_monitor_"+d.deviceDiag().LastHealth)
		// Subsequent read/close errors must not overwrite the recorded first cause.
		d.recordDiagError(StageDeviceRead, ErrService, "mac_read_closed")
		if gotStage != StageDeviceMonitor || gotErr != ErrService || gotDetail != "mac_monitor_route_missing" {
			t.Fatalf("primary cause = (%s, %v, %s), want (device_monitor, ErrService, mac_monitor_route_missing)", gotStage, gotErr, gotDetail)
		}
		diag := d.deviceDiag()
		if diag.LastErrorStage != StageDeviceMonitor || diag.LastErrorDetail != "mac_monitor_route_missing" || diag.HealthRetries != 0 {
			t.Fatalf("unexpected device diag: %+v", diag)
		}
	})

	t.Run("errno-classification-table", func(t *testing.T) {
		for err, want := range map[error]string{
			unix.EBADF:        "mac_read_ebadf",
			unix.EIO:          "mac_read_eio",
			unix.ENXIO:        "mac_read_enxio",
			unix.ENETDOWN:     "mac_read_enetdown",
			unix.EHOSTUNREACH: "mac_read_ehostunreach",
			unix.ENOTCONN:     "mac_read_enotconn",
			unix.EPIPE:        "mac_read_epipe",
			unix.EINVAL:       "mac_read_einval",
			unix.ENOBUFS:      "mac_read_enobufs",
			unix.EMSGSIZE:     "mac_read_emsgsize",
			unix.EACCES:       "mac_read_errno_other",
		} {
			if got := macErrnoDetail("mac_read", err); got != want {
				t.Errorf("macErrnoDetail(%v) = %q, want %q", err, got, want)
			}
		}
	})
}

func TestMacAllPublicScopeAndUpstreamPolicy(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d := &macDevice{
		allPublic:   true,
		hasUpstream: true,
		upstream:    [4]byte{203, 0, 113, 5},
		ctx:         ctx,
		cancel:      cancel,
	}
	if !d.acceptsRemote([4]byte{192, 0, 2, 1}) || !d.acceptsRemote([4]byte{198, 51, 100, 9}) {
		t.Fatal("public IPv4 targets rejected")
	}
	for _, blocked := range [][4]byte{
		{203, 0, 113, 5}, // configured upstream
		{192, 168, 1, 1}, // LAN
		{10, 0, 0, 1},    // LAN
		{127, 0, 0, 1},   // loopback
		{100, 64, 0, 1},  // CGNAT
	} {
		if d.acceptsRemote(blocked) {
			t.Fatalf("accepted excluded IPv4 %v", blocked)
		}
	}
	if _, err := d.DialUpstream(t.Context(), "198.51.100.9:3128"); err != ErrTarget {
		t.Fatalf("DialUpstream accepted non-upstream host: %v", err)
	}
	if _, err := d.DialUpstream(t.Context(), "203.0.113.5:3128"); err != ErrDial {
		t.Fatalf("DialUpstream on canceled ctx = %v, want ErrDial", err)
	}
}

func TestMacReadZeroProbeAndEOFClassification(t *testing.T) {
	newPair := func(t *testing.T, sockType int) (*os.File, *os.File) {
		t.Helper()
		pair, err := unix.Socketpair(unix.AF_UNIX, sockType, 0)
		if err != nil {
			t.Fatal(err)
		}
		var files [2]*os.File
		for i, fd := range pair {
			unix.CloseOnExec(fd)
			if err := unix.SetNonblock(fd, true); err != nil {
				t.Fatal(err)
			}
			files[i] = os.NewFile(uintptr(fd), "pair")
			t.Cleanup(func() { _ = files[i].Close() })
			if err := files[i].SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		return files[0], files[1]
	}

	makeIPv4Frame := func(src, dst [4]byte) []byte {
		frame := make([]byte, 24)
		binary.BigEndian.PutUint32(frame[:4], unix.AF_INET)
		frame[4], frame[7] = 0x45, 20
		copy(frame[16:20], src[:])
		copy(frame[20:24], dst[:])
		return frame
	}

	t.Run("transient-zero-datagram-then-eagain-recovers", func(t *testing.T) {
		devFile, peerFile := newPair(t, unix.SOCK_DGRAM)
		d := &macDevice{
			ctx:      t.Context(),
			tun:      net.Interface{MTU: 1280},
			source:   [4]byte{192, 0, 2, 2},
			target:   [4]byte{192, 0, 2, 1},
			file:     devFile,
			healthFn: func() (string, bool) { return "ok", false },
		}
		// Send an isolated 0-byte datagram first so the probe sees EAGAIN.
		peerRaw, err := peerFile.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var writeErr error
		if err := peerRaw.Control(func(fd uintptr) {
			_, writeErr = unix.Write(int(fd), nil)
		}); err != nil || writeErr != nil {
			t.Fatalf("zero-byte datagram write failed: ctrl=%v write=%v", err, writeErr)
		}

		want := makeIPv4Frame(d.source, d.target)
		go func() {
			time.Sleep(20 * time.Millisecond)
			_, _ = peerFile.Write(want)
		}()

		buf := make([]byte, d.MTU())
		n, err := d.ReadPacket(buf)
		if err != nil || !bytes.Equal(buf[:n], want[4:]) {
			t.Fatalf("ReadPacket after transient zero datagram = (%d, %v), want packet", n, err)
		}
		diag := d.deviceDiag()
		if diag.ReadZeroIgnored != 1 || diag.PacketsRead != 1 || diag.LastErrorDetail != "none" {
			t.Fatalf("unexpected diag after transient zero recovery: %+v", diag)
		}
	})

	t.Run("zero-datagram-immediately-followed-by-packet-recovers", func(t *testing.T) {
		devFile, peerFile := newPair(t, unix.SOCK_DGRAM)
		d := &macDevice{
			ctx:      t.Context(),
			tun:      net.Interface{MTU: 1280},
			source:   [4]byte{192, 0, 2, 2},
			target:   [4]byte{192, 0, 2, 1},
			file:     devFile,
			healthFn: func() (string, bool) { return "ok", false },
		}
		peerRaw, err := peerFile.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var writeErr error
		if err := peerRaw.Control(func(fd uintptr) {
			_, writeErr = unix.Write(int(fd), nil)
		}); err != nil || writeErr != nil {
			t.Fatalf("zero-byte datagram write failed: ctrl=%v write=%v", err, writeErr)
		}
		want := makeIPv4Frame(d.source, d.target)
		if _, err := peerFile.Write(want); err != nil {
			t.Fatal(err)
		}

		buf := make([]byte, d.MTU())
		n, err := d.ReadPacket(buf)
		if err != nil || !bytes.Equal(buf[:n], want[4:]) {
			t.Fatalf("ReadPacket after queued zero+packet = (%d, %v), want packet", n, err)
		}
		diag := d.deviceDiag()
		if diag.ReadZeroIgnored != 1 || diag.PacketsRead != 1 || diag.LastErrorDetail != "none" {
			t.Fatalf("unexpected diag after inline packet recovery: %+v", diag)
		}
	})

	t.Run("true-peer-eof-reports-hup-and-stops", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			health     string
			wantDetail string
		}{
			{"healthy", "ok", "mac_read_eof_hup_healthy"},
			{"detached", "tun_missing", "mac_read_eof_hup_tun_missing"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				devFile, peerFile := newPair(t, unix.SOCK_STREAM)
				_ = peerFile.Close()
				d := &macDevice{
					ctx:      t.Context(),
					tun:      net.Interface{MTU: 1280},
					file:     devFile,
					healthFn: func() (string, bool) { return tc.health, false },
				}
				buf := make([]byte, d.MTU())
				if _, err := d.ReadPacket(buf); err != ErrDeviceUnavailable {
					t.Fatalf("ReadPacket on peer EOF = %v, want ErrDeviceUnavailable", err)
				}
				diag := d.deviceDiag()
				if diag.ReadZeroIgnored != 0 || diag.LastErrorDetail != tc.wantDetail {
					t.Fatalf("diag = %+v, want ReadZeroIgnored=0 LastErrorDetail=%q", diag, tc.wantDetail)
				}
			})
		}
	})

	t.Run("unhealthy-device-on-zero-read-fails-with-health-detail", func(t *testing.T) {
		devFile, peerFile := newPair(t, unix.SOCK_DGRAM)
		peerRaw, err := peerFile.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var writeErr error
		if err := peerRaw.Control(func(fd uintptr) {
			_, writeErr = unix.Write(int(fd), nil)
		}); err != nil || writeErr != nil {
			t.Fatalf("zero-byte datagram write failed: ctrl=%v write=%v", err, writeErr)
		}
		d := &macDevice{
			ctx:      t.Context(),
			tun:      net.Interface{MTU: 1280},
			file:     devFile,
			healthFn: func() (string, bool) { return "route_missing", false },
		}
		buf := make([]byte, d.MTU())
		if _, err := d.ReadPacket(buf); err != ErrDeviceUnavailable {
			t.Fatalf("ReadPacket on unhealthy zero read = %v, want ErrDeviceUnavailable", err)
		}
		diag := d.deviceDiag()
		if diag.ReadZeroIgnored != 0 || diag.LastErrorDetail != "mac_read_eof_health_route_missing" || diag.LastHealth != "route_missing" {
			t.Fatalf("unexpected unhealthy zero-read diag: %+v", diag)
		}
	})

	t.Run("zero-burst-is-bounded", func(t *testing.T) {
		devFile, peerFile := newPair(t, unix.SOCK_DGRAM)
		peerRaw, err := peerFile.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		for range macMaxConsecutiveZeroReads + 2 {
			var writeErr error
			if err := peerRaw.Control(func(fd uintptr) {
				_, writeErr = unix.Write(int(fd), nil)
			}); err != nil || writeErr != nil {
				t.Fatalf("zero-byte burst write failed: ctrl=%v write=%v", err, writeErr)
			}
		}
		d := &macDevice{
			ctx:      t.Context(),
			tun:      net.Interface{MTU: 1280},
			file:     devFile,
			healthFn: func() (string, bool) { return "ok", false },
		}
		buf := make([]byte, d.MTU())
		if _, err := d.ReadPacket(buf); err != ErrDeviceUnavailable {
			t.Fatalf("ReadPacket on zero burst = %v, want ErrDeviceUnavailable", err)
		}
		diag := d.deviceDiag()
		if diag.LastErrorDetail != "mac_read_eof_sticky_pollin" && diag.LastErrorDetail != "mac_read_eof_sticky" && diag.LastErrorDetail != "mac_read_eof_zero_burst" {
			t.Fatalf("unexpected zero-burst diag detail: %+v", diag)
		}
	})
}
