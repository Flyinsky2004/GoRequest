package desktop

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gorequest/internal/capture"
)

// GR64 remembers the last explicitly selected capture mode in the shared local
// config. These tests drive the real product paths (configStore and
// App.GR53CaptureSetMode / App.gr53Capture) against a temp config file. They
// never start a session and never touch a capture device.

func gr64WriteConfigFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write config %s: %v", path, err)
	}
}

func gr64AssertFileContent(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("config %s was rewritten on read:\n got: %s\nwant: %s", path, got, want)
	}
}

func gr64OpenTestApp(t *testing.T, cfgPath, dir string) *App {
	t.Helper()
	m, _ := newTestManagerAt(t, cfgPath)
	if err := m.openProject(dir); err != nil {
		t.Fatalf("openProject(%q): %v", dir, err)
	}
	return m.workspaces[len(m.workspaces)-1]
}

func TestGR64CaptureModeStoreDefaultsAndRoundTrip(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	s := newConfigStore(cfgPath)
	if got := s.captureMode(); got != capture.ModeProxy {
		t.Fatalf("new config captureMode = %q, want %q", got, capture.ModeProxy)
	}
	// Reading the default must not create the file (no migration save).
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reading the default created the config file: stat err = %v", err)
	}

	// An unrelated preference must survive every mode write.
	s.setAppearance("Dark")
	s.setCaptureAutoSaveHistory(true)

	for _, mode := range []capture.Mode{capture.ModeTUN, capture.ModePassive, capture.ModeProxy, capture.ModePassive} {
		s.setCaptureMode(mode)
		if got := s.captureMode(); got != mode {
			t.Fatalf("in-memory captureMode = %q, want %q", got, mode)
		}
		// A separate store instance (the next launch) must read the value back
		// from disk, not from this instance's memory.
		reloaded := newConfigStore(cfgPath)
		if got := reloaded.captureMode(); got != mode {
			t.Fatalf("persisted captureMode = %q, want %q", got, mode)
		}
		if got := reloaded.appearance(); got != "Dark" {
			t.Fatalf("appearance lost after writing mode %q: %q", mode, got)
		}
		if !reloaded.captureAutoSaveHistory() {
			t.Fatalf("auto-save preference lost after writing mode %q", mode)
		}
	}
}

func TestGR64CaptureModeDuplicateWriteLeavesFileUntouched(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	s := newConfigStore(cfgPath)
	s.setCaptureMode(capture.ModeTUN)
	before, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat after first write: %v", err)
	}
	s.setCaptureMode(capture.ModeTUN)
	after, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat after duplicate write: %v", err)
	}
	// The setter skips the save when the value is unchanged; a rewrite would
	// replace the file through os.Rename and change its identity.
	if !os.SameFile(before, after) {
		t.Fatal("re-selecting the saved mode rewrote the config file")
	}
	if got := newConfigStore(cfgPath).captureMode(); got != capture.ModeTUN {
		t.Fatalf("persisted captureMode = %q, want %q", got, capture.ModeTUN)
	}
}

func TestGR64CaptureModeIllegalChoiceIsRejected(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	s := newConfigStore(cfgPath)
	s.setCaptureMode(capture.ModeTUN)
	beforeS, beforeErr := os.ReadFile(cfgPath)
	if beforeErr != nil {
		t.Fatalf("read config: %v", beforeErr)
	}

	s.setCaptureMode(capture.Mode("bogus"))
	if got := s.captureMode(); got != capture.ModeTUN {
		t.Fatalf("illegal mode changed the in-memory value to %q", got)
	}
	if got := newConfigStore(cfgPath).captureMode(); got != capture.ModeTUN {
		t.Fatalf("illegal mode was persisted: captureMode = %q", got)
	}
	gr64AssertFileContent(t, cfgPath, beforeS)
}

func TestGR64CaptureModeOldAndUnknownConfigsFallBackToProxy(t *testing.T) {
	dir := t.TempDir()

	oldPath := filepath.Join(dir, "old.json")
	old := []byte("{\n  \"appearance\": \"Light\",\n  \"capture\": {\"inspectModal\": true}\n}\n")
	gr64WriteConfigFile(t, oldPath, old)
	oldStore := newConfigStore(oldPath)
	if got := oldStore.captureMode(); got != capture.ModeProxy {
		t.Fatalf("old config captureMode = %q, want %q", got, capture.ModeProxy)
	}
	if got := oldStore.appearance(); got != "Light" {
		t.Fatalf("old config appearance = %q, want Light", got)
	}
	if !oldStore.captureInspectModal() {
		t.Fatal("old config inspectModal preference lost")
	}
	gr64AssertFileContent(t, oldPath, old) // reading must not migrate

	unknownPath := filepath.Join(dir, "unknown.json")
	unknown := []byte("{\"capture\": {\"mode\": \"spdy\", \"inspectModal\": true}}\n")
	gr64WriteConfigFile(t, unknownPath, unknown)
	if got := newConfigStore(unknownPath).captureMode(); got != capture.ModeProxy {
		t.Fatalf("unknown stored mode = %q, want %q", got, capture.ModeProxy)
	}
	gr64AssertFileContent(t, unknownPath, unknown)

	emptyPath := filepath.Join(dir, "empty.json")
	empty := []byte("{\"capture\": {\"mode\": \"\"}}\n")
	gr64WriteConfigFile(t, emptyPath, empty)
	if got := newConfigStore(emptyPath).captureMode(); got != capture.ModeProxy {
		t.Fatalf("empty stored mode = %q, want %q", got, capture.ModeProxy)
	}
}

func TestGR64CaptureModeNilAndMemoryOnlyStores(t *testing.T) {
	var missing *configStore
	if got := missing.captureMode(); got != capture.ModeProxy {
		t.Fatalf("nil store captureMode = %q, want %q", got, capture.ModeProxy)
	}
	missing.setCaptureMode(capture.ModeTUN) // must not panic

	s := newConfigStore("")
	s.setCaptureMode(capture.ModePassive)
	if got := s.captureMode(); got != capture.ModePassive {
		t.Fatalf("memory-only captureMode = %q, want %q", got, capture.ModePassive)
	}
	if got := newConfigStore("").captureMode(); got != capture.ModeProxy {
		t.Fatalf("fresh memory-only store = %q, want %q", got, capture.ModeProxy)
	}
	if err := s.save(); err != nil {
		t.Fatalf("save with empty path should be a no-op, got %v", err)
	}
}

func TestGR64RestoresLastModeIntoRestartedWindow(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	dir := writeProject(t, "GR64 Restore")

	a1 := gr64OpenTestApp(t, cfgPath, dir)
	if c := a1.gr53Capture(false); c != nil {
		t.Fatal("capture controller exists before the capture page is used")
	}
	ctrl1 := a1.gr53Capture(true)
	if got := ctrl1.selectedMode(); got != capture.ModeProxy {
		t.Fatalf("fresh controller selectedMode = %q, want %q", got, capture.ModeProxy)
	}

	for _, mode := range []capture.Mode{capture.ModeTUN, capture.ModePassive, capture.ModeProxy} {
		a1.GR53CaptureSetMode(mode)
		if got := ctrl1.selectedMode(); got != mode {
			t.Fatalf("selectedMode after switch = %q, want %q", got, mode)
		}
		if got := newConfigStore(cfgPath).captureMode(); got != mode {
			t.Fatalf("mode %q was not persisted, got %q", mode, got)
		}

		// Restart: a new Manager reads the same file and builds a new App.
		restarted := gr64OpenTestApp(t, cfgPath, dir)
		ctrl2 := restarted.gr53Capture(true)
		if got := ctrl2.selectedMode(); got != mode {
			t.Fatalf("restarted window selected %q, want %q", got, mode)
		}
		// Restoring only seeds the draft: no session, no error state.
		if ctrl2.session != nil {
			t.Fatalf("restoring %q started a session", mode)
		}
		if got := ctrl2.displayState(); got != "" {
			t.Fatalf("restoring %q left state %q", mode, got)
		}
		if ctrl2.startErr != nil {
			t.Fatalf("restoring %q produced startErr %v", mode, ctrl2.startErr)
		}
	}
}

func TestGR64ExistingWindowDraftIsNotOverridden(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	dirA := writeProject(t, "GR64 Window A")
	dirB := writeProject(t, "GR64 Window B")

	m, _ := newTestManagerAt(t, cfgPath)
	if err := m.openProject(dirA); err != nil {
		t.Fatalf("openProject(A): %v", err)
	}
	aA := m.workspaces[len(m.workspaces)-1]
	aA.GR53CaptureSetMode(capture.ModeTUN)
	ctrlA := aA.gr53Capture(false)
	if ctrlA == nil || ctrlA.selectedMode() != capture.ModeTUN {
		t.Fatal("window A did not switch to TUN")
	}

	// A second window reads the shared preference once when its controller is
	// created.
	if err := m.openProject(dirB); err != nil {
		t.Fatalf("openProject(B): %v", err)
	}
	aB := m.workspaces[len(m.workspaces)-1]
	ctrlB := aB.gr53Capture(true)
	if got := ctrlB.selectedMode(); got != capture.ModeTUN {
		t.Fatalf("second window selectedMode = %q, want %q", got, capture.ModeTUN)
	}

	// A switch in window B only moves B's draft; window A keeps its own, while
	// the shared preference records the most recent explicit choice.
	aB.GR53CaptureSetMode(capture.ModeProxy)
	if got := ctrlA.selectedMode(); got != capture.ModeTUN {
		t.Fatalf("window A draft changed to %q", got)
	}
	if got := newConfigStore(cfgPath).captureMode(); got != capture.ModeProxy {
		t.Fatalf("shared preference = %q, want %q", got, capture.ModeProxy)
	}
}

func TestGR64ModeSelectionRefusesFrozenIllegalAndDestroyedChanges(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	dir := writeProject(t, "GR64 Frozen")

	a := gr64OpenTestApp(t, cfgPath, dir)
	ctrl := a.gr53Capture(true)
	a.GR53CaptureSetMode(capture.ModeTUN)
	if got := ctrl.selectedMode(); got != capture.ModeTUN {
		t.Fatalf("selectedMode = %q, want %q", got, capture.ModeTUN)
	}

	// An illegal mode is refused before any state or preference changes.
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	a.GR53CaptureSetMode(capture.Mode("bogus"))
	if got := ctrl.selectedMode(); got != capture.ModeTUN {
		t.Fatalf("illegal mode moved the draft to %q", got)
	}
	gr64AssertFileContent(t, cfgPath, before)

	// A live session freezes the draft: switching must move neither the draft
	// nor the saved preference. The stub is never started.
	ctrl.session = newGR53CaptureTestStubSession(context.Background(),
		capture.Config{Mode: capture.ModeTUN}, capture.Snapshot{State: capture.Running})
	a.GR53CaptureSetMode(capture.ModePassive)
	if got := ctrl.modeIndex; got != 1 {
		t.Fatalf("frozen draft modeIndex = %d, want 1", got)
	}
	if got := newConfigStore(cfgPath).captureMode(); got != capture.ModeTUN {
		t.Fatalf("frozen switch overwrote the preference: %q", got)
	}
	ctrl.session = nil

	// A destroyed controller refuses changes the same way.
	ctrl.destroyed = true
	a.GR53CaptureSetMode(capture.ModeProxy)
	if got := ctrl.modeIndex; got != 1 {
		t.Fatalf("destroyed draft modeIndex = %d, want 1", got)
	}
	if got := newConfigStore(cfgPath).captureMode(); got != capture.ModeTUN {
		t.Fatalf("destroyed switch overwrote the preference: %q", got)
	}
}

func TestGR64StoppedSessionHistoryKeepsFrozenMode(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	dir := writeProject(t, "GR64 History")

	a := gr64OpenTestApp(t, cfgPath, dir)
	ctrl := a.gr53Capture(true)
	a.GR53CaptureSetMode(capture.ModeTUN)

	// Simulate a stopped TUN session whose final configuration is retained.
	ctrl.final = &gr60FinalCapture{
		hasCfg: true,
		cfg:    capture.Config{Mode: capture.ModeTUN, Scope: capture.ScopeSingleIPv4},
	}

	// A draft switch after stop is allowed and remembered for the next launch.
	a.GR53CaptureSetMode(capture.ModeProxy)
	if got := ctrl.selectedMode(); got != capture.ModeProxy {
		t.Fatalf("draft mode after stop = %q, want %q", got, capture.ModeProxy)
	}
	if got := newConfigStore(cfgPath).captureMode(); got != capture.ModeProxy {
		t.Fatalf("preference after stop switch = %q, want %q", got, capture.ModeProxy)
	}
	// ...but the retained history still reports the mode that produced it.
	mode, scope := ctrl.historyModeAndScope()
	if mode != capture.ModeTUN {
		t.Fatalf("stopped history mode = %q, want %q", mode, capture.ModeTUN)
	}
	if scope != string(capture.ScopeSingleIPv4) {
		t.Fatalf("stopped history scope = %q, want %q", scope, capture.ScopeSingleIPv4)
	}
}
