package capture

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/header"
)

type diagFaultDevice struct {
	*stackTestDevice
	closeErr error
	diag     DeviceDiag
}

func (d *diagFaultDevice) Close() error {
	_ = d.stackTestDevice.Close()
	return d.closeErr
}

func (d *diagFaultDevice) deviceDiag() DeviceDiag {
	return d.diag
}

func TestDiagnosticsPreservesPrimaryCauseAcrossCleanupFailure(t *testing.T) {
	base := stackNewDevice()
	base.in <- nil // triggers EOF on ReadPacket during Serve
	dev := &diagFaultDevice{
		stackTestDevice: base,
		closeErr:        ErrCleanup,
		diag: DeviceDiag{
			Kind:            "utun",
			MTU:             1380,
			Open:            false,
			HealthChecks:    2,
			HealthRetries:   1,
			LastHealth:      "ok",
			PacketsNonIPv4:  3,
			PacketsFiltered: 1,
			ReadZeroIgnored: 2,
			LastErrorStage:  StageDeviceRead,
			LastErrorDetail: "mac_read_eof",
			CleanupDetail:   "mac_route_detach_timeout",
		},
	}

	cfg := Config{Mode: ModeTUN, TargetIPv4: stackTestTarget, Exit: Direct}
	b := backends{
		stack: installed.stack,
		device: func(ctx context.Context, _ Config) (Device, error) {
			if sink := diagSinkFromContext(ctx); sink != nil {
				// Simulate device reporting its primary read fault before returning.
				go func() {
					// Record primary fault immediately once Serve starts reading.
					sink.recordFault(StageDeviceRead, ErrService, "mac_read_eof")
				}()
			}
			return dev, nil
		},
	}

	s, err := b.start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("session did not finish")
	}

	snap := s.Snapshot()
	if !errors.Is(snap.Error, ErrCleanup) || snap.State != Failed {
		t.Fatalf("terminal state=%s err=%v, want failed/ErrCleanup", snap.State, snap.Error)
	}
	d := snap.Diagnostics
	if d.PrimaryStage != StageDeviceRead || d.PrimaryError != "service" || d.PrimaryDetail != "mac_read_eof" {
		t.Fatalf("primary cause overwritten or lost: stage=%s err=%s detail=%s", d.PrimaryStage, d.PrimaryError, d.PrimaryDetail)
	}
	if d.TerminalError != "cleanup" || d.CleanupState != CleanupFailed || d.CleanupDetail != "mac_route_detach_timeout" {
		t.Fatalf("cleanup diagnostics mismatch: term=%s state=%s detail=%s", d.TerminalError, d.CleanupState, d.CleanupDetail)
	}
	if d.OpenMS < 0 || d.RunningMS < 0 || d.FirstErrorMS < 0 || d.DoneMS < 0 {
		t.Fatalf("missing relative timings: %+v", d)
	}

	text := d.Format()
	for _, want := range []string{
		"GoRequest Capture Diagnostics v1",
		"cause.primary_stage=device_read",
		"cause.primary_error=service",
		"cause.primary_detail=mac_read_eof",
		"cause.terminal_error=cleanup",
		"cleanup.state=failed",
		"cleanup.detail=mac_route_detach_timeout",
		"device.kind=utun",
		"device.mtu=1380",
		"device.health_retries=1",
		"device.packets_non_ipv4=3",
		"device.read_zero_ignored=2",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("formatted diagnostics missing %q:\n%s", want, text)
		}
	}
}

func TestDiagnosticsStackReadAndWriteDistinctCauses(t *testing.T) {
	t.Run("stack-write-short", func(t *testing.T) {
		d := stackNewDevice()
		d.writeErr = io.ErrShortWrite
		d.in <- stackTestSegment(1, 0, header.TCPFlagSyn, "")
		s := d.start(t, Direct)
		select {
		case <-s.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("session did not exit on short write")
		}
		diag := s.Snapshot().Diagnostics
		if diag.PrimaryStage != StageStackWrite || diag.PrimaryError != "service" || diag.PrimaryDetail != "stack_write_short" {
			t.Fatalf("unexpected write primary cause: %+v", diag)
		}
		if diag.CleanupState != CleanupOK {
			t.Fatalf("cleanup state=%s, want ok", diag.CleanupState)
		}
	})

	t.Run("stack-read-eof", func(t *testing.T) {
		d := stackNewDevice()
		d.in <- nil
		s := d.start(t, Direct)
		select {
		case <-s.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("session did not exit on read EOF")
		}
		diag := s.Snapshot().Diagnostics
		if diag.PrimaryStage != StageStackRead || diag.PrimaryError != "service" || diag.PrimaryDetail != "stack_read_eof" {
			t.Fatalf("unexpected read primary cause: %+v", diag)
		}
	})

	t.Run("open-device-detail-preserved", func(t *testing.T) {
		cfg := Config{Mode: ModeTUN, TargetIPv4: stackTestTarget, Exit: Direct}
		b := backends{
			stack: installed.stack,
			device: func(ctx context.Context, _ Config) (Device, error) {
				diagSinkFromContext(ctx).recordOpenDetail("mac_daemon_hello_timeout")
				return nil, ErrHelperTimeout
			},
		}
		s, err := b.start(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-s.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("session did not exit on open failure")
		}
		diag := s.Snapshot().Diagnostics
		if diag.PrimaryStage != StageOpenDevice || diag.PrimaryError != "helper_timeout" || diag.PrimaryDetail != "mac_daemon_hello_timeout" {
			t.Fatalf("open detail not preserved: %+v", diag)
		}
	})
}

func TestDiagnosticsRedactsAddressesCredentialsPathsAndRawErrors(t *testing.T) {
	cfg := Config{
		Mode:       ModeTUN,
		TargetIPv4: "203.0.113.42",
		Exit:       SOCKS5,
		Upstream:   "198.51.100.7:1080",
	}
	rawErr := errors.New("CANARY_RAW_ERR /Users/alice/secret Bearer-Token-XYZ 203.0.113.42")
	d := NewDiagnostics(cfg, Failed, StageOpenDevice, rawErr, "/Users/alice/path CANARY_DETAIL")
	d.OSVersion = "27.2.1; rm -rf / CANARY_VER"
	d.HelperState = HelperState("CANARY_HELPER_STATE /Users/alice")
	d.HelperError = "CANARY_HELPER_ERR"
	d.Device.Kind = "CANARY_KIND"
	d.Device.LastHealth = "CANARY_HEALTH"
	d.Device.LastErrorDetail = "CANARY_DEV_ERR"
	d.Device.CleanupDetail = "CANARY_CLEANUP"

	text := d.Format()
	for _, forbidden := range []string{
		"203.0.113.42",
		"198.51.100.7",
		"1080",
		"alice",
		"Bearer",
		"CANARY_",
		"/Users/",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("diagnostics leaked forbidden marker %q:\n%s", forbidden, text)
		}
	}
	if !strings.Contains(text, "config.target_configured=true") ||
		!strings.Contains(text, "config.upstream_configured=true") ||
		!strings.Contains(text, "cause.primary_error=unknown") ||
		!strings.Contains(text, "cause.primary_detail=unknown") {
		t.Fatalf("unexpected sanitized formatting:\n%s", text)
	}
}

func TestSnapshotActiveFlowsAndLiveBytes(t *testing.T) {
	s := &Session{
		cfg:   Config{Mode: ModeProxy, ListenPort: 8080, Exit: Direct},
		ctx:   t.Context(),
		state: Running,
	}
	f1, err := s.Begin(CONNECT, "alpha.example:443")
	if err != nil {
		t.Fatal(err)
	}
	f2, err := s.Begin(HTTP, "beta.example:80")
	if err != nil {
		t.Fatal(err)
	}
	f1.AddBytes(120, 480)
	f2.AddBytes(64, 0)

	snap := s.Snapshot()
	if snap.Active != 2 || len(snap.ActiveFlows) != 2 || len(snap.Records) != 0 {
		t.Fatalf("unexpected active snapshot: active=%d activeFlows=%d records=%d", snap.Active, len(snap.ActiveFlows), len(snap.Records))
	}
	if !snap.ActiveFlows[0].Active || snap.ActiveFlows[0].Target != "alpha.example:443" || snap.ActiveFlows[0].UpBytes != 120 || snap.ActiveFlows[0].DownBytes != 480 {
		t.Fatalf("unexpected first active flow: %+v", snap.ActiveFlows[0])
	}
	if !snap.ActiveFlows[1].Active || snap.ActiveFlows[1].Target != "beta.example:80" || snap.ActiveFlows[1].UpBytes != 64 {
		t.Fatalf("unexpected second active flow: %+v", snap.ActiveFlows[1])
	}
	if snap.Diagnostics.FlowsActive != 2 || snap.Diagnostics.FlowsStarted != 2 || snap.Diagnostics.FlowsFinished != 0 {
		t.Fatalf("unexpected diagnostics flow counts: %+v", snap.Diagnostics)
	}

	// Mutating returned ActiveFlows must not alias session state.
	snap.ActiveFlows[0].Target = "mutated"
	if s.Snapshot().ActiveFlows[0].Target != "alpha.example:443" {
		t.Fatal("aliased ActiveFlows slice")
	}

	f1.Finish(200, 900, 0, nil)
	snap = s.Snapshot()
	if snap.Active != 1 || len(snap.ActiveFlows) != 1 || snap.ActiveFlows[0].Target != "beta.example:80" {
		t.Fatalf("expected only beta active after alpha finished: %+v", snap.ActiveFlows)
	}
	if len(snap.Records) != 1 || snap.Records[0].Active || snap.Records[0].Target != "alpha.example:443" || snap.Records[0].DownBytes != 900 {
		t.Fatalf("expected alpha in completed records: %+v", snap.Records)
	}

	f2.Finish(64, 128, 200, nil)
	snap = s.Snapshot()
	if snap.Active != 0 || len(snap.ActiveFlows) != 0 || len(snap.Records) != 2 {
		t.Fatalf("expected all flows finished: active=%d activeFlows=%d records=%d", snap.Active, len(snap.ActiveFlows), len(snap.Records))
	}
	if snap.Diagnostics.FlowsFinished != 2 {
		t.Fatalf("FlowsFinished = %d, want 2", snap.Diagnostics.FlowsFinished)
	}
}
