package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/ipgeo"
)

// gr60TestHistoryStore is an in-memory capture.HistoryStore that records what
// the auto-save path wrote and can block or fail deterministically.
type gr60TestHistoryStore struct {
	mu          sync.Mutex
	dir         string
	entries     []capture.HistoryEntry
	nextID      int
	saves       int
	deletes     int
	saveErr     error
	lastMode    capture.Mode
	lastScope   string
	lastRecords []capture.Record
	lastPackets []capture.PacketRecord

	// beforeSave blocks Save until it is closed; saveStarted receives one
	// signal when Save is entered. saved and deleted signal completed writes
	// so tests synchronize on real events instead of sleeping.
	beforeSave  chan struct{}
	saveStarted chan struct{}
	saved       chan struct{}
	deleted     chan struct{}
	listed      chan struct{}
}

func newGR60TestHistoryStore(dir string) *gr60TestHistoryStore {
	return &gr60TestHistoryStore{
		dir:     dir,
		saved:   make(chan struct{}, 8),
		deleted: make(chan struct{}, 8),
		listed:  make(chan struct{}, 16),
	}
}

func (s *gr60TestHistoryStore) Dir() string { return s.dir }

func (s *gr60TestHistoryStore) List() ([]capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.listed <- struct{}{}:
	default:
	}
	return append([]capture.HistoryEntry(nil), s.entries...), nil
}

func (s *gr60TestHistoryStore) Save(name string, mode capture.Mode, scope, source string, records []capture.Record, packets []capture.PacketRecord) (capture.HistoryEntry, error) {
	if s.saveStarted != nil {
		select {
		case s.saveStarted <- struct{}{}:
		default:
		}
	}
	if s.beforeSave != nil {
		<-s.beforeSave
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return capture.HistoryEntry{}, s.saveErr
	}
	s.nextID++
	entry := capture.HistoryEntry{
		ID:          fmt.Sprintf("gr60-hist-%d", s.nextID),
		Name:        name,
		CreatedAt:   time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		Mode:        mode,
		Scope:       scope,
		FlowCount:   len(records),
		PacketCount: len(packets),
		FileSize:    int64(2048 + len(packets)*64),
		Source:      source,
	}
	s.entries = append(s.entries, entry)
	s.saves++
	s.lastMode = mode
	s.lastScope = scope
	s.lastRecords = append([]capture.Record(nil), records...)
	s.lastPackets = append([]capture.PacketRecord(nil), packets...)
	select {
	case s.saved <- struct{}{}:
	default:
	}
	return entry, nil
}

func (s *gr60TestHistoryStore) ImportFile(name, srcPath, source string) (capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	entry := capture.HistoryEntry{
		ID:        fmt.Sprintf("gr60-hist-%d", s.nextID),
		Name:      name,
		CreatedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		Source:    source,
		PCAPPath:  srcPath,
		FileSize:  1024,
	}
	s.entries = append(s.entries, entry)
	return entry, nil
}

func (s *gr60TestHistoryStore) Load(id string) (*capture.CaptureArchive, capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.entries {
		if entry.ID == id {
			return &capture.CaptureArchive{
				Name:      entry.Name,
				CreatedAt: entry.CreatedAt,
				Records:   []capture.Record{{ID: 1, Target: "offline.example:80", Protocol: capture.HTTP}},
				Packets:   []capture.PacketRecord{{Seq: 1, FlowID: 1}},
			}, entry, nil
		}
	}
	return nil, capture.HistoryEntry{}, capture.ErrHistoryNotFound
}

func (s *gr60TestHistoryStore) Rename(id, newName string) (capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].ID == id {
			s.entries[i].Name = newName
			return s.entries[i], nil
		}
	}
	return capture.HistoryEntry{}, capture.ErrHistoryNotFound
}

func (s *gr60TestHistoryStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.entries[:0]
	found := false
	for _, entry := range s.entries {
		if entry.ID == id {
			found = true
			continue
		}
		kept = append(kept, entry)
	}
	if !found {
		return capture.ErrHistoryNotFound
	}
	s.entries = kept
	s.deletes++
	select {
	case s.deleted <- struct{}{}:
	default:
	}
	return nil
}

func (s *gr60TestHistoryStore) counters() (saves, deletes int, entries int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves, s.deletes, len(s.entries)
}

func (s *gr60TestHistoryStore) lastWrite() (capture.Mode, string, []capture.Record, []capture.PacketRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastMode, s.lastScope,
		append([]capture.Record(nil), s.lastRecords...),
		append([]capture.PacketRecord(nil), s.lastPackets...)
}

func (s *gr60TestHistoryStore) addEntry(name string) capture.HistoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	entry := capture.HistoryEntry{
		ID:          fmt.Sprintf("gr60-hist-%d", s.nextID),
		Name:        name,
		CreatedAt:   time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		Mode:        capture.ModeProxy,
		Scope:       string(capture.ScopeSingleIPv4),
		FlowCount:   1,
		PacketCount: 1,
		FileSize:    1024,
	}
	s.entries = append(s.entries, entry)
	return entry
}

func gr60TestPacket(flowID uint64) capture.PacketRecord {
	return capture.PacketRecord{
		Seq: 1, FlowID: flowID,
		Timestamp: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		Direction: capture.DirUp,
		Src:       "10.0.0.2:52000", Dst: "93.184.216.34:80",
		L4Proto: capture.TCP, AppProto: capture.AppHTTP,
		TotalLen: 100, CapturedLen: 44, TCPFlags: 0x18,
		Raw:     []byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"),
		Summary: "PSH,ACK",
	}
}

// gr60StartStubSession installs a stub session with one HTTP record, one packet
// and one plaintext exchange, then starts it on the UI thread.
func gr60StartStubSession(t *testing.T, a *App, w *gr53CaptureTestWindow, cfgHook func(*gr53CaptureController)) *gr53CaptureTestStubSession {
	t.Helper()
	ctrl := a.gr53Capture(false)
	if ctrl == nil {
		t.Fatal("capture controller missing")
	}
	if cfgHook != nil {
		cfgHook(ctrl)
	}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	rec := capture.Record{
		ID: 7, Started: now, Duration: 20 * time.Millisecond,
		Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
		AppProto: capture.AppHTTP, HasHTTP: true, Target: "api.example.com:80", StatusCode: 200,
		Sniff: &capture.SniffInfo{Proto: capture.AppHTTP, Version: "HTTP/1.1",
			Host: "api.example.com", Method: "GET", Path: "/v1/items", Summary: "GET /v1/items"},
	}
	exchange := &capture.HTTPExchange{
		FlowID: 7, Scheme: "http", Method: "GET", Host: "api.example.com",
		Path: "/v1/items", URL: "http://api.example.com/v1/items", Proto: "HTTP/1.1",
		RequestHeaders:  []capture.HTTPHeader{{Name: "X-Demo", Value: "1"}},
		StatusCode:      200,
		StatusText:      "OK",
		ResponseHeaders: []capture.HTTPHeader{{Name: "Content-Type", Value: "text/plain"}},
		ResponseBody:    []byte("ok"),
	}
	var stub *gr53CaptureTestStubSession
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
			State:      capture.Running,
			ListenAddr: cfg.ListenAddr(),
			Active:     1,
			Records:    []capture.Record{rec},
		})
		stub.setInspectData([]capture.PacketRecord{gr60TestPacket(7)}, map[uint64]*capture.HTTPExchange{7: exchange})
		return stub, nil
	}
	w.do(func() { a.GR53CaptureStart() })
	if stub == nil || ctrl.session == nil {
		t.Fatal("stub session did not start")
	}
	return stub
}

func TestGR60CaptureMessagesAndSettingsLayout(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		for _, width := range []int{1240, 640} {
			t.Run(fmt.Sprintf("%s/w%d", lang, width), func(t *testing.T) {
				a, _, w := openGR53CaptureTestProject(t, fmt.Sprintf("GR60 Settings %s %d", lang, width))
				a.mgr.cfg.cfg.Language = string(lang)
				m := a.gr53CaptureMsg()
				store := newGR60TestHistoryStore(t.TempDir())
				store.addEntry("existing-archive")
				a.GR53OpenCapture()
				ctrl := a.gr53Capture(false)
				ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
				a.gr59CaptureReloadHistory()

				tt := ui.NewTester(w.view(a), width, 900)
				tt.Frame()
				if !tt.HasText(m.SettingsLabel) || !tt.HasText(m.AutoSaveLabel) {
					t.Fatalf("missing settings or auto-save entry: %v", tt.Texts())
				}
				if width >= 840 {
					gr53CaptureWaitCond(t, w, "history sidebar listed", func() bool {
						return !ctrl.historyBusy && len(ctrl.historyEntries) == 1
					})
					tt.Frame()
					if !tt.HasText(m.HistoryPanelTitle) || !tt.HasText("existing-archive") {
						t.Fatalf("wide history sidebar missing: %v", tt.Texts())
					}
					// The archive name owns its line; actions sit below it, so
					// English buttons cannot squeeze the name.
					nameRect, okName := tt.Find("existing-archive")
					openRect, okOpen := tt.Find(m.HistoryOpen)
					if !okName || !okOpen || nameRect.Y+nameRect.H > openRect.Y {
						t.Fatalf("history name/actions share a row: name=%+v open=%+v", nameRect, openRect)
					}
				} else {
					// Narrow history is collapsed until its toggle is used.
					if tt.HasText("existing-archive") {
						t.Fatal("narrow history should start collapsed")
					}
					if err := tt.Click(m.HistoryButton); err != nil {
						t.Fatalf("expand narrow history: %v", err)
					}
					gr53CaptureWaitCond(t, w, "narrow history listed", func() bool {
						return !ctrl.historyBusy && len(ctrl.historyEntries) == 1
					})
					tt.Frame()
					if !tt.HasText("existing-archive") {
						t.Fatalf("narrow expanded history missing: %v", tt.Texts())
					}
				}

				gr60OpenCaptureSettings(t, tt, a, m)
				for _, want := range []string{
					m.SettingsTitle, m.AutoSaveLabel, m.AutoSaveHint,
					m.InspectDefaultLabel, m.GeoTitle, m.GeoAttribution, m.GeoLicense,
				} {
					if !tt.HasText(want) {
						t.Fatalf("settings sheet missing %q; texts=%v", want, tt.Texts())
					}
				}
				// The detail layout preference is remembered independently.
				gr64ScrollSettingsRightTo(t, tt, width, 900, m.InspectModalLabel)
				if err := tt.Click(m.InspectModalLabel); err != nil {
					t.Fatalf("choose large detail window: %v", err)
				}
				tt.Frame()
				if !a.mgr.cfg.captureInspectModal() {
					t.Fatal("detail layout preference did not persist")
				}
				gr64ScrollSettingsRightTo(t, tt, width, 900, m.InspectDockLabel)
				if err := tt.Click(m.InspectDockLabel); err != nil {
					t.Fatalf("choose docked details: %v", err)
				}
				tt.Frame()
				if a.mgr.cfg.captureInspectModal() {
					t.Fatal("docked detail preference did not persist")
				}
				// Auto-save is opt-in and persists across a config reload.
				// Target the modal's checkbox label so the click never lands on
				// the capture page's duplicate row behind the modal backdrop.
				if a.mgr.cfg.captureAutoSaveHistory() {
					t.Fatal("auto-save must default to off")
				}
				autoSaveModalLabel := gr64CaptureSettingsAutoSaveLabel(m)
				gr64ScrollSettingsRightTo(t, tt, width, 900, autoSaveModalLabel)
				if err := tt.Click(autoSaveModalLabel); err != nil {
					t.Fatalf("toggle auto-save in modal: %v", err)
				}
				tt.Frame()
				if !a.showSettings {
					t.Fatal("toggling modal auto-save dismissed Settings instead of clicking the modal checkbox")
				}
				if !a.mgr.cfg.captureAutoSaveHistory() {
					t.Fatal("auto-save toggle did not persist")
				}
				if !newConfigStore(a.mgr.cfg.path).captureAutoSaveHistory() {
					t.Fatal("auto-save preference did not survive a config reload")
				}
			})
		}
	}
}

func TestGR60CaptureInspectDockModalToggleAndCopy(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR60 Inspect")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = 15 * time.Millisecond })

	var copied string
	ctrl.writeClipboardFn = func(_ *ui.Context, text string) bool {
		copied = text
		return true
	}
	tt := ui.NewTester(w.view(a), 1240, 900)
	tt.Frame()
	if err := tt.Click("api.example.com:80"); err != nil {
		t.Fatalf("select HTTP flow: %v", err)
	}
	tt.Frame()
	if !ctrl.hasSelFlow || !tt.HasText(m.InspectTitle) || ctrl.inspectModalOpen {
		t.Fatalf("docked detail missing: hasSel=%v modal=%v", ctrl.hasSelFlow, ctrl.inspectModalOpen)
	}
	// Record-level copies use the real captured values.
	if err := tt.Click(m.InspectCopyTarget); err != nil {
		t.Fatalf("copy target: %v", err)
	}
	if copied != "api.example.com:80" {
		t.Fatalf("copied target = %q", copied)
	}
	if err := tt.Click(m.InspectCopyRecord); err != nil {
		t.Fatalf("copy record: %v", err)
	}
	if !strings.Contains(copied, "api.example.com:80") || strings.Contains(copied, "HTTP/1.1 200 OK") {
		t.Fatalf("record copy leaked payload or missed metadata: %q", copied)
	}

	// Switch to the large window; selection, packet and tab state survive.
	w.do(func() { ctrl.packetQuery = "PSH" })
	if err := tt.Click(m.InspectOpenLarge); err != nil {
		t.Fatalf("open large detail window: %v", err)
	}
	tt.Frame()
	if !a.mgr.cfg.captureInspectModal() || !ctrl.inspectModalOpen || !tt.HasText(m.InspectDockBelow) {
		t.Fatal("large detail window did not open or remember its layout")
	}
	if ctrl.packetQuery != "PSH" {
		t.Fatalf("layout switch lost the packet filter: %q", ctrl.packetQuery)
	}
	// Escape closes the window without reopening it on the next frame.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if ctrl.inspectModalOpen || tt.HasText(m.InspectTitle) {
		t.Fatal("dismissed detail window reopened by itself")
	}
	// Re-selecting the same record reopens it in the remembered place.
	if err := tt.Click("api.example.com:80"); err != nil {
		t.Fatalf("reselect flow: %v", err)
	}
	tt.Frame()
	if !ctrl.inspectModalOpen || !tt.HasText(m.InspectDockBelow) {
		t.Fatal("re-selecting the record did not reopen the large window")
	}
	// Dock back below and verify the same state is kept.
	if err := tt.Click(m.InspectDockBelow); err != nil {
		t.Fatalf("dock detail: %v", err)
	}
	tt.Frame()
	if a.mgr.cfg.captureInspectModal() || ctrl.inspectModalOpen || !tt.HasText(m.InspectOpenLarge) {
		t.Fatal("docking the detail window failed or lost its state")
	}

	// Packet field copy: the Src copy icon copies the field's full value.
	tt.Frame()
	copied = ""
	gr65InspectScrollTo(t, tt, 1240, 900, m, m.InspectCopyValue+" Src", 24, 0, true)
	if err := tt.Click(m.InspectCopyValue + " Src"); err != nil {
		t.Fatalf("copy packet field: %v", err)
	}
	if copied != gr60TestPacket(7).Src {
		t.Fatalf("copied packet field = %q", copied)
	}
	// Full packet Hex and payload text are explicit, separate actions.
	gr65InspectScrollTo(t, tt, 1240, 900, m, m.InspectTabHex, 20, 0, false)
	if err := tt.Click(m.InspectTabHex); err != nil {
		t.Fatalf("open Hex tab: %v", err)
	}
	tt.Advance(2 * time.Second)
	tt.Frame()
	copied = ""
	gr65InspectScrollTo(t, tt, 1240, 900, m, m.InspectCopyHex, 24, 0, false)
	if err := tt.Click(m.InspectCopyHex); err != nil {
		t.Fatalf("copy full packet hex: %v", err)
	}
	if !strings.Contains(copied, "48 54 54 50") {
		t.Fatalf("full packet hex copy missing bytes: %q", copied)
	}
	copied = ""
	gr65InspectScrollTo(t, tt, 1240, 900, m, m.InspectCopyText, 24, 0, false)
	if err := tt.Click(m.InspectCopyText); err != nil {
		t.Fatalf("copy payload text: %v", err)
	}
	if !strings.Contains(copied, "HTTP/1.1 200 OK") {
		t.Fatalf("payload text copy missing text: %q", copied)
	}

	// HTTP request/response copies preserve headers, order and body newlines.
	// Scroll each icon into the docked detail viewport before clicking so
	// MyGo never dispatches the click outside the scroll container's clip.
	w.do(func() { ctrl.packetTab = 2 })
	tt.Advance(2 * time.Second)
	tt.Frame()
	copied = ""
	gr65InspectScrollTo(t, tt, 1240, 900, m, m.InspectCopyRequest, 24, 0, true)
	if err := tt.Click(m.InspectCopyRequest); err != nil {
		t.Fatalf("copy request: %v", err)
	}
	// The separately stored Host is added because the header list omits it.
	wantRequest := "GET /v1/items HTTP/1.1\r\nHost: api.example.com\r\nX-Demo: 1\r\n\r\n"
	if copied != wantRequest {
		t.Fatalf("request copy = %q, want %q", copied, wantRequest)
	}
	copied = ""
	gr65InspectScrollTo(t, tt, 1240, 900, m, m.InspectCopyResponse, 24, 0, true)
	if err := tt.Click(m.InspectCopyResponse); err != nil {
		t.Fatalf("copy response: %v", err)
	}
	if copied != "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\nok" {
		t.Fatalf("response copy = %q", copied)
	}
	// The first header-value copy icon is the request X-Demo value.
	copied = ""
	gr65InspectScrollTo(t, tt, 1240, 900, m, m.InspectCopyValue+" X-Demo", 24, 0, true)
	if err := tt.Click(m.InspectCopyValue + " X-Demo"); err != nil {
		t.Fatalf("copy header value: %v", err)
	}
	if copied != "1" {
		t.Fatalf("header value copy = %q", copied)
	}
	if !ctrl.hasSelFlow || ctrl.selFlow.ID != 7 {
		t.Fatal("copy actions changed the selected flow")
	}
	gr65InspectWaitLocalIO(t, w, a, ctrl)
}

func TestGR60CaptureAutoSaveOffOnceAndAfterStopActions(t *testing.T) {
	t.Run("off-writes-nothing", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "GR60 AutoSave Off")
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		store := newGR60TestHistoryStore(t.TempDir())
		ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
		stub := gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = 15 * time.Millisecond })
		w.do(func() { a.GR53CaptureStop() })
		gr53CaptureWaitCond(t, w, "stopped", func() bool { return ctrl.session == nil && ctrl.final != nil })
		if saves, _, _ := store.counters(); saves != 0 {
			t.Fatalf("auto-save wrote %d archives while off", saves)
		}
		if stub == nil {
			t.Fatal("missing stub")
		}
		// The frozen final capture still serves manual save and export.
		gr53CaptureWaitCond(t, w, "history idle", func() bool { return !ctrl.historyBusy })
		w.do(func() { a.GR59CaptureSaveHistory() })
		gr53CaptureWaitCond(t, w, "manual save after stop", func() bool {
			saves, _, _ := store.counters()
			return saves == 1 && !ctrl.historyBusy
		})
		mode, scope, records, packets := store.lastWrite()
		if mode != capture.ModeProxy || scope != string(capture.ScopeSingleIPv4) ||
			len(records) != 1 || len(packets) != 1 {
			t.Fatalf("manual save from frozen data = mode %s scope %q records %d packets %d",
				mode, scope, len(records), len(packets))
		}
		var exported int
		ctrl.saveDialogFn = func() (string, error) { return filepath.Join(t.TempDir(), "gr60.pcap"), nil }
		ctrl.exportPCAPFn = func(_ string, packets []capture.PacketRecord) (int, error) {
			exported = len(packets)
			return len(packets), nil
		}
		w.do(func() { a.GR59CaptureExportPCAP() })
		gr53CaptureWaitCond(t, w, "export after stop", func() bool {
			return !ctrl.exporting && exported == 1
		})
		// Clear drops the frozen copy, so cleared records cannot be re-saved.
		w.do(func() { a.GR53CaptureClear() })
		if ctrl.final != nil || ctrl.packetCount() != 0 {
			t.Fatal("Clear did not release the frozen final capture")
		}
	})

	t.Run("on-saves-exactly-once-with-frozen-config", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "GR60 AutoSave On")
		a.mgr.cfg.setCaptureAutoSaveHistory(true)
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		store := newGR60TestHistoryStore(t.TempDir())
		ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
		gr60StartStubSession(t, a, w, func(c *gr53CaptureController) {
			c.refreshInterval = 15 * time.Millisecond
			c.modeIndex = 1
			c.tunScopeIndex = 0
			c.targetIPv4Text = "192.0.2.10"
		})
		w.do(func() { a.GR53CaptureStop() })
		gr53CaptureWaitCond(t, w, "auto-save once", func() bool {
			saves, _, _ := store.counters()
			return ctrl.session == nil && saves == 1 && !ctrl.autoSaving
		})
		mode, scope, records, packets := store.lastWrite()
		if mode != capture.ModeTUN || scope != string(capture.ScopeSingleIPv4) {
			t.Fatalf("auto-save config = mode %s scope %q", mode, scope)
		}
		if len(records) != 1 || len(packets) != 1 {
			t.Fatalf("auto-save data = %d records %d packets", len(records), len(packets))
		}
		// A second stop of the same finished session does not save again.
		w.do(func() { a.GR53CaptureStop() })
		if saves, _, _ := store.counters(); saves != 1 {
			t.Fatalf("session saved %d times", saves)
		}
		// Starting a new session releases the previous frozen data.
		a.GR53CaptureSetMode(capture.ModeProxy)
		gr60StartStubSession(t, a, w, nil)
		if ctrl.final != nil {
			t.Fatal("new session kept the previous frozen capture")
		}
	})

	t.Run("save-failure-is-visible", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "GR60 AutoSave Fail")
		a.mgr.cfg.setCaptureAutoSaveHistory(true)
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		store := newGR60TestHistoryStore(t.TempDir())
		store.saveErr = errors.New("disk full")
		ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
		gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = 15 * time.Millisecond })
		w.do(func() { a.GR53CaptureStop() })
		m := a.gr53CaptureMsg()
		gr53CaptureWaitCond(t, w, "auto-save failure", func() bool {
			return ctrl.session == nil && !ctrl.autoSaving && ctrl.historyErr == m.AutoSaveFailed
		})
		tt := ui.NewTester(w.view(a), 1240, 900)
		tt.Frame()
		if !tt.HasText(m.AutoSaveFailed) {
			t.Fatalf("auto-save failure not visible: %v", tt.Texts())
		}
	})

	t.Run("window-close-saves-running-session", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "GR60 AutoSave Close")
		a.mgr.cfg.setCaptureAutoSaveHistory(true)
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		store := newGR60TestHistoryStore(t.TempDir())
		ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
		gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = 15 * time.Millisecond })
		w.Close()
		select {
		case <-store.saved:
		case <-time.After(3 * time.Second):
			t.Fatal("window close did not auto-save the running session")
		}
		if saves, _, _ := store.counters(); saves != 1 {
			t.Fatalf("window close saved %d archives", saves)
		}
	})

	t.Run("clear-cancels-a-pending-auto-save", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "GR60 AutoSave Clear")
		a.mgr.cfg.setCaptureAutoSaveHistory(true)
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		store := newGR60TestHistoryStore(t.TempDir())
		store.beforeSave = make(chan struct{})
		store.saveStarted = make(chan struct{}, 1)
		ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
		gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = 15 * time.Millisecond })
		w.do(func() { a.GR53CaptureStop() })
		gr53CaptureWaitCond(t, w, "auto-save blocked in store", func() bool { return ctrl.final != nil })
		select {
		case <-store.saveStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("auto-save never reached the store")
		}
		w.do(func() { a.GR53CaptureClear() })
		close(store.beforeSave)
		select {
		case <-store.deleted:
		case <-time.After(3 * time.Second):
			t.Fatal("cleared capture was not removed from history")
		}
		if saves, deletes, entries := store.counters(); saves != 1 || deletes != 1 || entries != 0 {
			t.Fatalf("cleared capture resurrected: saves=%d deletes=%d entries=%d", saves, deletes, entries)
		}
	})
}

func TestGR60CaptureGeoStatesAndLookups(t *testing.T) {
	if got, want := gr60FormatLocation(ipgeo.Location{
		Country: "China", CountryCode: "CN", Continent: "Asia", ContinentCode: "AS",
	}), "China (CN) · Asia (AS)"; got != want {
		t.Fatalf("location format = %q, want %q", got, want)
	}
	if got, want := gr60FormatLocation(ipgeo.Location{CountryCode: "CN", ContinentCode: "AS"}), "CN · AS"; got != want {
		t.Fatalf("code-only location format = %q, want %q", got, want)
	}

	t.Run("missing-database-stays-offline", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "GR60 Geo Missing")
		ctrl := a.gr53Capture(true)
		ctrl.geoDirFn = func() string { return t.TempDir() }
		t.Cleanup(func() { gr65InspectDrainLocalIO(t, w, a, ctrl) })
		a.GR53OpenCapture()
		gr65InspectWaitLocalIO(t, w, a, ctrl)
		// Re-entering capturePageChanged must not start a second load.
		a.capturePageChanged()
		gr53CaptureWaitCond(t, w, "geo load attempt", func() bool {
			return !ctrl.geo.loading && ctrl.geo.attempted && ctrl.geo.missing && !ctrl.historyBusy
		})
		w.do(func() {
			if ctrl.geo.loadGen != 1 {
				t.Fatalf("duplicate geo load attempt: loadGen=%d", ctrl.geo.loadGen)
			}
		})
		m := a.gr53CaptureMsg()
		tt := ui.NewTester(w.view(a), 1240, 900)
		tt.Frame()
		gr60OpenCaptureSettings(t, tt, a, m)
		gr64ScrollSettingsRightTo(t, tt, 1240, 900, m.GeoDownload)
		for _, want := range []string{m.GeoMissing, m.GeoDownload, m.GeoAttribution, m.GeoLicense} {
			if !tt.HasText(want) {
				t.Fatalf("missing geo state %q; texts=%v", want, tt.Texts())
			}
		}
	})

	t.Run("loading-state-and-download-failure", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "GR60 Geo Loading")
		ctrl := a.gr53Capture(true)
		loadRelease := make(chan struct{})
		loadDone := make(chan struct{})
		var releaseOnce sync.Once
		ctrl.geoDirFn = func() string { return t.TempDir() }
		ctrl.geoLoadFn = func(string) (*ipgeo.Database, error) {
			defer close(loadDone)
			<-loadRelease
			return nil, os.ErrNotExist
		}
		ctrl.geoDownloadFn = func(context.Context, string) (*ipgeo.Database, error) {
			return nil, errors.New("network down")
		}
		t.Cleanup(func() {
			releaseOnce.Do(func() { close(loadRelease) })
			select {
			case <-loadDone:
			case <-time.After(2 * time.Second):
				t.Errorf("timed out waiting for mock geo load goroutine")
			}
			gr65InspectDrainLocalIO(t, w, a, ctrl)
		})
		a.GR53OpenCapture()
		m := a.gr53CaptureMsg()
		gr53CaptureWaitCond(t, w, "geo loading", func() bool { return ctrl.geo.loading })
		tt := ui.NewTester(w.view(a), 1240, 900)
		tt.Frame()
		gr60OpenCaptureSettings(t, tt, a, m)
		if !tt.HasText(m.GeoLoading) {
			t.Fatalf("missing loading state; texts=%v", tt.Texts())
		}
		releaseOnce.Do(func() { close(loadRelease) })
		select {
		case <-loadDone:
		case <-time.After(2 * time.Second):
			t.Fatal("mock geo load did not return after release")
		}
		gr53CaptureWaitCond(t, w, "geo load completed missing", func() bool {
			return !ctrl.geo.loading && ctrl.geo.missing && !ctrl.geo.loadFailed && !ctrl.historyBusy
		})
		tt.Frame()
		gr64ScrollSettingsRightTo(t, tt, 1240, 900, m.GeoDownload)
		if err := tt.Click(m.GeoDownload); err != nil {
			t.Fatalf("download geo database: %v", err)
		}
		gr53CaptureWaitCond(t, w, "geo download failed", func() bool {
			return !ctrl.geo.downloading && ctrl.geo.loadFailed && !ctrl.geo.missing
		})
		tt.Frame()
		if !tt.HasText(m.GeoDownloadFailed) {
			t.Fatalf("download failure not visible: %v", tt.Texts())
		}
		if !tt.HasText(m.GeoLoadFailed) {
			t.Fatalf("load/download failure state not visible: %v", tt.Texts())
		}
	})

	t.Run("download-success-updates-list-and-language-cache", func(t *testing.T) {
		db := gr60LoadTestGeoDB(t)
		a, _, w := openGR53CaptureTestProject(t, "GR60 Geo Ready")
		// Install all geo mocks before GR53OpenCapture so gr60EnsureGeoLoaded
		// never triggers a real disk load.
		ctrl := a.gr53Capture(true)
		var loadCalls atomic.Int32
		ctrl.geoDirFn = func() string { return t.TempDir() }
		ctrl.geoLoadFn = func(string) (*ipgeo.Database, error) {
			loadCalls.Add(1)
			return nil, os.ErrNotExist
		}
		ctrl.geoDownloadFn = func(context.Context, string) (*ipgeo.Database, error) { return db, nil }
		t.Cleanup(func() { gr65InspectDrainLocalIO(t, w, a, ctrl) })
		a.GR53OpenCapture()
		gr53CaptureWaitCond(t, w, "mock geo load attempt", func() bool {
			return !ctrl.geo.loading && ctrl.geo.attempted && ctrl.geo.missing && !ctrl.historyBusy
		})
		if got := loadCalls.Load(); got != 1 {
			t.Fatalf("mock geo load calls = %d, want 1", got)
		}
		m := a.gr53CaptureMsg()
		now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
		w.do(func() {
			ctrl.snapshot.Records = []capture.Record{{
				ID: 3, Started: now, Mode: capture.ModeProxy, Exit: capture.Direct,
				Protocol: capture.HTTP, AppProto: capture.AppHTTP, Target: "8.8.8.8:80", StatusCode: 200,
			}}
		})
		tt := ui.NewTester(w.view(a), 1240, 900)
		tt.Frame()
		gr60OpenCaptureSettings(t, tt, a, m)
		gr64ScrollSettingsRightTo(t, tt, 1240, 900, m.GeoDownload)
		if err := tt.Click(m.GeoDownload); err != nil {
			t.Fatalf("download geo database: %v", err)
		}
		gr53CaptureWaitCond(t, w, "geo database installed", func() bool {
			return !ctrl.geo.downloading && ctrl.geo.db != nil && !ctrl.geo.missing && !ctrl.geo.loadFailed
		})
		geo := a.gr60GeoForTarget(ctrl, "8.8.8.8:80")
		if geo == "" {
			t.Fatal("public target was not geolocated")
		}
		tt.Frame()
		if !tt.HasText(geo) {
			t.Fatalf("geo line %q not rendered; texts=%v", geo, tt.Texts())
		}
		if got := a.gr60GeoForTarget(ctrl, "192.168.1.1:80"); got != "" {
			t.Fatalf("private address was geolocated: %q", got)
		}
		if got := a.gr60GeoForTarget(ctrl, "example.com:443"); got != "" {
			t.Fatalf("domain was geolocated: %q", got)
		}
		// A language change invalidates the bounded cache.
		a.gr60GeoForTarget(ctrl, "8.8.8.8:80")
		if ctrl.geo.cacheLang != langEnglish {
			t.Fatalf("cache language = %q", ctrl.geo.cacheLang)
		}
		a.mgr.cfg.cfg.Language = string(langSimplifiedChinese)
		a.gr60GeoForTarget(ctrl, "8.8.8.8:80")
		if ctrl.geo.cacheLang != langSimplifiedChinese {
			t.Fatalf("cache language after switch = %q", ctrl.geo.cacheLang)
		}
		// The cache stays bounded.
		for i := 0; i < gr60GeoCacheMax+64; i++ {
			a.gr60GeoForTarget(ctrl, fmt.Sprintf("8.8.%d.%d:80", i/256, i%256))
		}
		if len(ctrl.geo.cache) > gr60GeoCacheMax {
			t.Fatalf("geo cache grew to %d entries", len(ctrl.geo.cache))
		}
	})

	t.Run("close-prevents-stale-writeback", func(t *testing.T) {
		t.Run("in-flight-load", func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "GR60 Geo Close Load")
			ctrl := a.gr53Capture(true)
			loadStarted := make(chan struct{}, 1)
			loadRelease := make(chan struct{})
			loadDone := make(chan struct{})
			var releaseOnce sync.Once
			ctrl.geoDirFn = func() string { return t.TempDir() }
			ctrl.geoLoadFn = func(string) (*ipgeo.Database, error) {
				defer close(loadDone)
				select {
				case loadStarted <- struct{}{}:
				default:
				}
				<-loadRelease
				return &ipgeo.Database{}, nil
			}
			t.Cleanup(func() {
				releaseOnce.Do(func() { close(loadRelease) })
				select {
				case <-loadDone:
				case <-time.After(2 * time.Second):
					t.Errorf("timed out waiting for closed geo load")
				}
				gr65InspectDrainLocalIO(t, w, a, ctrl)
			})
			a.GR53OpenCapture()
			select {
			case <-loadStarted:
			case <-time.After(2 * time.Second):
				t.Fatal("mock geo load did not start")
			}
			gr53CaptureWaitCond(t, w, "history idle before close", func() bool {
				return ctrl.geo.loading && !ctrl.historyBusy
			})
			var loadGenBefore int
			w.do(func() { loadGenBefore = ctrl.geo.loadGen })
			w.Close()
			w.do(func() {
				if !ctrl.destroyed || ctrl.geo.loading || ctrl.geo.db != nil || ctrl.geo.loadGen <= loadGenBefore {
					t.Fatalf("close did not invalidate in-flight load: destroyed=%v loading=%v db=%v gen=%d->%d",
						ctrl.destroyed, ctrl.geo.loading, ctrl.geo.db != nil, loadGenBefore, ctrl.geo.loadGen)
				}
			})
			releaseOnce.Do(func() { close(loadRelease) })
			select {
			case <-loadDone:
			case <-time.After(2 * time.Second):
				t.Fatal("closed geo load did not exit")
			}
			w.do(func() {
				if ctrl.geo.db != nil || ctrl.geo.loadFailed || ctrl.geo.missing || ctrl.geo.loading || ctrl.geo.downloading || ctrl.geo.staleLoads != 0 {
					t.Fatalf("stale load wrote back after close: db=%v failed=%v missing=%v loading=%v dl=%v stale=%d",
						ctrl.geo.db != nil, ctrl.geo.loadFailed, ctrl.geo.missing, ctrl.geo.loading, ctrl.geo.downloading, ctrl.geo.staleLoads)
				}
			})
		})

		t.Run("in-flight-download", func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "GR60 Geo Close Download")
			ctrl := a.gr53Capture(true)
			dlStarted := make(chan struct{}, 1)
			dlRelease := make(chan struct{})
			dlDone := make(chan struct{})
			var releaseOnce sync.Once
			var dlCtx atomic.Pointer[context.Context]
			ctrl.geoDirFn = func() string { return t.TempDir() }
			ctrl.geoLoadFn = func(string) (*ipgeo.Database, error) { return nil, os.ErrNotExist }
			ctrl.geoDownloadFn = func(ctx context.Context, _ string) (*ipgeo.Database, error) {
				defer close(dlDone)
				dlCtx.Store(&ctx)
				select {
				case dlStarted <- struct{}{}:
				default:
				}
				// Ignore ctx cancellation intentionally to verify destroyed/generation
				// guards still block stale success writebacks after close.
				<-dlRelease
				return &ipgeo.Database{}, nil
			}
			t.Cleanup(func() {
				releaseOnce.Do(func() { close(dlRelease) })
				select {
				case <-dlDone:
				case <-time.After(2 * time.Second):
					t.Errorf("timed out waiting for closed geo download")
				}
				gr65InspectDrainLocalIO(t, w, a, ctrl)
			})
			a.GR53OpenCapture()
			gr53CaptureWaitCond(t, w, "initial geo load finished", func() bool {
				return !ctrl.geo.loading && ctrl.geo.missing && !ctrl.historyBusy
			})
			var prevStatus string
			var dlGen int
			w.do(func() {
				prevStatus = a.status
				a.GR60CaptureDownloadGeo()
				dlGen = ctrl.geo.generation
			})
			select {
			case <-dlStarted:
			case <-time.After(2 * time.Second):
				t.Fatal("mock geo download did not start")
			}
			w.Close()
			if ptr := dlCtx.Load(); ptr == nil {
				t.Fatal("download context not captured")
			} else {
				select {
				case <-(*ptr).Done():
				case <-time.After(2 * time.Second):
					t.Fatal("closing window did not cancel in-flight geo download context")
				}
				if !errors.Is((*ptr).Err(), context.Canceled) {
					t.Fatalf("download ctx err = %v, want context.Canceled", (*ptr).Err())
				}
			}
			w.do(func() {
				if !ctrl.destroyed || ctrl.geo.downloading || ctrl.geo.generation <= dlGen {
					t.Fatalf("close did not invalidate download: destroyed=%v dl=%v gen=%d->%d",
						ctrl.destroyed, ctrl.geo.downloading, dlGen, ctrl.geo.generation)
				}
			})
			releaseOnce.Do(func() { close(dlRelease) })
			select {
			case <-dlDone:
			case <-time.After(2 * time.Second):
				t.Fatal("closed geo download did not exit")
			}
			w.do(func() {
				if ctrl.geo.db != nil || ctrl.geo.downloading || ctrl.geo.loadFailed || a.status != prevStatus || a.feedbackPending != nil {
					t.Fatalf("stale download wrote back after close: db=%v dl=%v failed=%v status=%q feedback=%+v",
						ctrl.geo.db != nil, ctrl.geo.downloading, ctrl.geo.loadFailed, a.status, a.feedbackPending)
				}
			})
		})
	})
}

func TestGR60CopyHeadersHostBinaryAndResponseLine(t *testing.T) {
	headers := make([]capture.HTTPHeader, 0, 512)
	for i := 0; i < 512; i++ {
		headers = append(headers, capture.HTTPHeader{Name: fmt.Sprintf("X-%03d", i), Value: fmt.Sprintf("%d", i)})
	}
	ex := &capture.HTTPExchange{
		Method: "GET", Path: "/items", Proto: "HTTP/1.1", Host: "api.example.com",
		RequestHeaders:  headers,
		StatusCode:      204,
		StatusText:      "No Content",
		ResponseHeaders: []capture.HTTPHeader{{Name: "X-Resp", Value: "yes"}},
	}
	m := &gr53CaptureMessagesEn
	req := gr60FormatHTTPRequestCopy(m, ex)
	if !strings.HasPrefix(req, "GET /items HTTP/1.1\r\nHost: api.example.com\r\n") {
		t.Fatalf("request copy must add the separately stored Host: %q", req)
	}
	// The copy uses every captured header, not the 100-row display cap.
	if !strings.Contains(req, "X-511: 511\r\n") {
		t.Fatalf("request copy truncated at the display cap; last header missing")
	}
	resp := gr60FormatHTTPResponseCopy(m, ex)
	if !strings.HasPrefix(resp, "HTTP/1.1 204 No Content\r\nX-Resp: yes\r\n") {
		t.Fatalf("response copy must include the protocol/status line: %q", resp)
	}

	// A captured Host header is not duplicated.
	withHost := append([]capture.HTTPHeader{{Name: "host", Value: "api.example.com"}}, headers...)
	ex.RequestHeaders = withHost
	if got := strings.Count(gr60FormatHTTPRequestCopy(m, ex), "api.example.com"); got != 1 {
		t.Fatalf("Host header duplicated %d times", got)
	}

	// NUL bytes are binary even when the rest is valid UTF-8.
	if got := gr60BodyCopyText([]byte{0x00, 'A', 'B'}); !strings.Contains(got, "00 41 42") {
		t.Fatalf("NUL payload not copied as hex: %q", got)
	}
	if got := gr60BodyCopyText([]byte("line\n")); got != "line\n" {
		t.Fatalf("UTF-8 text copy lost its newline: %q", got)
	}
}

func TestGR60ManagerSharedHistoryStoreAndWriteWait(t *testing.T) {
	m, _ := newTestManager(t)
	dir := filepath.Join(t.TempDir(), "capture-history")
	s1, err := m.captureHistoryStore(dir)
	if err != nil {
		t.Fatalf("open shared store: %v", err)
	}
	s2, err := m.captureHistoryStore(dir)
	if err != nil || s1 != s2 {
		t.Fatalf("manager returned independent stores: %v", err)
	}

	// Concurrent saves through the shared instance must both survive; two
	// separate localHistoryStore instances would race on index.json.
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s1.Save(fmt.Sprintf("shared-%d", i), capture.ModeProxy,
				string(capture.ScopeSingleIPv4), "test", nil,
				[]capture.PacketRecord{{Seq: uint64(i + 1), L4Proto: capture.TCP, Raw: []byte{0x45, 0x00, 0x00, 0x14}}})
			if err != nil {
				t.Errorf("concurrent save %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	entries, err := s1.List()
	if err != nil || len(entries) != 2 {
		t.Fatalf("shared store lost concurrent saves: entries=%d err=%v", len(entries), err)
	}

	// The exit wait observes a dispatched write and is bounded.
	started := make(chan struct{})
	release := make(chan struct{})
	m.goCaptureWrite(func() {
		close(started)
		<-release
	})
	<-started
	begin := time.Now()
	m.WaitCaptureWrites(30 * time.Millisecond)
	if elapsed := time.Since(begin); elapsed < 20*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("bounded wait elapsed %v", elapsed)
	}
	close(release)
	m.WaitCaptureWrites(time.Second)
}

func TestGR60AutoSaveSeparatesLiveFromArchive(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR60 Source Isolation")
	a.mgr.cfg.setCaptureAutoSaveHistory(true)
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	store := newGR60TestHistoryStore(t.TempDir())
	ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
	gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = 15 * time.Millisecond })
	// Browse an offline archive while the live session keeps running.
	offline := &capture.CaptureArchive{
		Name:    "offline.pcap",
		Records: []capture.Record{{ID: 99, Target: "offline.example:80", Protocol: capture.HTTP}},
		Packets: []capture.PacketRecord{{Seq: 9, FlowID: 99, Raw: []byte("offline")}},
	}
	w.do(func() { ctrl.archive = offline })
	w.do(func() { a.GR53CaptureStop() })
	gr53CaptureWaitCond(t, w, "live auto-save", func() bool {
		saves, _, _ := store.counters()
		return ctrl.session == nil && saves == 1
	})
	_, _, records, packets := store.lastWrite()
	if len(packets) != 1 || packets[0].FlowID != 7 {
		t.Fatalf("auto-save used archive packets: %+v", packets)
	}
	if len(records) != 1 || records[0].Target != "api.example.com:80" {
		t.Fatalf("auto-save used archive records: %+v", records)
	}
	if ctrl.archive == nil || ctrl.archive.Packets[0].FlowID != 99 {
		t.Fatal("auto-save disturbed the offline archive")
	}
}

func TestGR60AutoSaveAfterQuickRestartRefreshesHistoryOnly(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR60 Quick Restart")
	a.mgr.cfg.setCaptureAutoSaveHistory(true)
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	store := newGR60TestHistoryStore(t.TempDir())
	store.beforeSave = make(chan struct{})
	store.saveStarted = make(chan struct{}, 1)
	ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }
	gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = 15 * time.Millisecond })
	w.do(func() { a.GR53CaptureStop() })
	gr53CaptureWaitCond(t, w, "old session frozen", func() bool { return ctrl.final != nil })
	select {
	case <-store.saveStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("old auto-save never reached the store")
	}

	// Start the next session before the previous auto-save finishes.
	next := gr60StartStubSession(t, a, w, nil)
	if ctrl.session != next || ctrl.generation == 0 {
		t.Fatal("new session did not start")
	}
	// Drop any List signals queued before the restart.
	for {
		select {
		case <-store.listed:
			continue
		default:
		}
		break
	}
	close(store.beforeSave)
	select {
	case <-store.saved:
	case <-time.After(2 * time.Second):
		t.Fatal("old auto-save did not complete")
	}
	// The old success must refresh history even though its generation is gone.
	select {
	case <-store.listed:
	case <-time.After(2 * time.Second):
		t.Fatal("stale auto-save success did not refresh history")
	}
	if ctrl.session != next {
		t.Fatal("stale auto-save success replaced the new session")
	}
	if ctrl.historyErr != "" || ctrl.autoSaving {
		t.Fatalf("stale auto-save success touched the new session: err=%q autoSaving=%v",
			ctrl.historyErr, ctrl.autoSaving)
	}
	// Finish without dispatching another save.
	a.mgr.cfg.setCaptureAutoSaveHistory(false)
	w.do(func() { a.GR53CaptureStop() })
	gr53CaptureWaitCond(t, w, "second session stopped", func() bool { return ctrl.session == nil })
}

func TestGR60GeoLoadDownloadRace(t *testing.T) {
	db := gr60LoadTestGeoDB(t)
	a, _, w := openGR53CaptureTestProject(t, "GR60 Geo Race")
	ctrl := a.gr53Capture(true)
	loadRelease := make(chan struct{})
	ctrl.geoDirFn = func() string { return t.TempDir() }
	ctrl.geoLoadFn = func(string) (*ipgeo.Database, error) {
		<-loadRelease
		return nil, errors.New("stale load")
	}
	ctrl.geoDownloadFn = func(context.Context, string) (*ipgeo.Database, error) { return db, nil }
	a.GR53OpenCapture()
	gr53CaptureWaitCond(t, w, "geo load started", func() bool { return ctrl.geo.loading })
	w.do(func() { a.GR60CaptureDownloadGeo() })
	gr53CaptureWaitCond(t, w, "download finished", func() bool {
		return !ctrl.geo.downloading && ctrl.geo.db != nil
	})
	close(loadRelease)
	gr53CaptureWaitCond(t, w, "stale load dropped", func() bool { return ctrl.geo.staleLoads > 0 })
	if ctrl.geo.loadFailed || ctrl.geo.missing || ctrl.geo.loading || ctrl.geo.db == nil {
		t.Fatalf("stale load overwrote download state: failed=%v missing=%v loading=%v db=%v",
			ctrl.geo.loadFailed, ctrl.geo.missing, ctrl.geo.loading, ctrl.geo.db != nil)
	}
}

// gr60LoadTestGeoDB loads the repository's pinned database copy into a private
// temp directory. It skips, rather than failing, when the resource is absent.
func gr60LoadTestGeoDB(t *testing.T) *ipgeo.Database {
	t.Helper()
	src := filepath.Join("..", "..", "resource", "dbip-country-lite-2026-11.mmdb")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Skipf("pinned IP database resource unavailable: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "dbip-country-lite-2026-11.mmdb"), data, 0o600); err != nil {
		t.Fatalf("write test IP database: %v", err)
	}
	db, err := ipgeo.Load(dir)
	if err != nil {
		t.Fatalf("load test IP database: %v", err)
	}
	return db
}

func TestGR60SwitchToProxyEndsHelperVisit(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "Capture mode switch")
	w.do(func() {
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		// Start a pending visit without contacting the platform helper.
		a.openCaptureSettings()
		ctrl.modeIndex = 1
		ctx, req := ctrl.helper.begin(capture.HelperInspect)
		if req == nil {
			t.Fatal("could not start helper visit")
		}
		defer req.cancel()
		a.GR53CaptureSetMode(capture.ModeProxy)
		if ctx.Err() != context.Canceled || ctrl.helper.pending != nil || !a.showSettings {
			t.Fatal("switching to proxy must cancel the helper and keep settings open")
		}
		ctrl.helper.finish(req, capture.HelperEnabled, nil)
		if ctrl.helper.ready() {
			t.Fatal("a stale completion authorized a later TUN visit")
		}
	})
}
