package desktop

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
)

// gr62cTestRecords builds four same-session records: three HTTP flows sharing
// one proxy port (the UX11 reproduction) and one DNS flow used for the
// application-protocol intersection case.
func gr62cTestRecords() []capture.Record {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	httpRec := func(id uint64, path string, status int) capture.Record {
		return capture.Record{
			ID: id, Started: now.Add(time.Duration(id) * time.Second),
			Duration: 20 * time.Millisecond,
			Mode:     capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
			AppProto: capture.AppHTTP, Target: "api.example.test:8080", StatusCode: status,
			Sniff: &capture.SniffInfo{
				Proto: capture.AppHTTP, Version: "HTTP/1.1", Host: "api.example.test",
				Method: "GET", Path: path, Summary: "GET " + path,
			},
		}
	}
	return []capture.Record{
		httpRec(1, "/search", 200),
		httpRec(2, "/error", 422),
		httpRec(3, "/list", 200),
		{
			ID: 4, Started: now.Add(4 * time.Second), Duration: 5 * time.Millisecond,
			Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.UDP,
			AppProto: capture.AppDNS, Target: "192.0.2.53:53",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppDNS, DNSType: "A", DNSQuery: "search.example.test",
				Summary: "DNS A search.example.test",
			},
		},
	}
}

func TestGR62CMessagesCoverEveryField(t *testing.T) {
	typ := reflect.TypeOf(gr62cCaptureMessages{})
	zh := reflect.ValueOf(gr62cCaptureMessagesZh)
	en := reflect.ValueOf(gr62cCaptureMessagesEn)
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type.Kind() != reflect.String {
			continue
		}
		if strings.TrimSpace(zh.Field(i).String()) == "" {
			t.Errorf("gr62cCaptureMessagesZh.%s is empty", f.Name)
		}
		if strings.TrimSpace(en.Field(i).String()) == "" {
			t.Errorf("gr62cCaptureMessagesEn.%s is empty", f.Name)
		}
	}
	for _, mode := range []capture.Mode{capture.ModeProxy, capture.ModeTUN, capture.ModePassive} {
		if gr62cNoRecordsNext(&gr62cCaptureMessagesEn, mode) == "" ||
			gr62cNoRecordsNext(&gr62cCaptureMessagesZh, mode) == "" {
			t.Errorf("no-records next step missing for mode %q", mode)
		}
	}
}

func TestGR62CSearchMatchesVisibleSummaries(t *testing.T) {
	records := gr62cTestRecords()
	for _, tc := range []struct {
		name    string
		query   string
		matched int
		newest  uint64
	}{
		{"path", " /ERROR ", 1, 2},
		{"status", "422", 1, 2},
		{"port", "8080", 3, 3},
		{"method and path", "get /list", 1, 3},
		{"target case", "API.EXAMPLE.TEST", 3, 3},
		{"dns summary", "search.example.test", 1, 4},
		{"dns query", "A search.example", 1, 4},
		{"no match", "no-such-summary", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			visible, matched := gr53CaptureVisibleRecords(records, tc.query, gr53CaptureMaxRenderRows)
			if matched != tc.matched {
				t.Fatalf("query %q matched %d, want %d", tc.query, matched, tc.matched)
			}
			if tc.matched > 0 {
				if len(visible) != tc.matched || visible[0].ID != tc.newest {
					t.Fatalf("query %q visible=%d newest=%d, want %d/%d",
						tc.query, len(visible), visible[0].ID, tc.matched, tc.newest)
				}
			}
		})
	}

	// The total is counted before the render cap, and newest-first order is
	// kept inside the capped slice.
	visible, matched := gr53CaptureVisibleRecords(records, "8080", 1)
	if matched != 3 || len(visible) != 1 || visible[0].ID != 3 {
		t.Fatalf("capped search = visible %+v matched %d, want newest 3 of 3", visible, matched)
	}

	// The protocol filter intersects the text search: DNS keeps only the DNS
	// flow, so the proxy-port query has no visible result.
	dns := gr59FilterRecordsByApp(records, capture.AppDNS)
	visible, matched = gr53CaptureVisibleRecords(dns, "8080", gr53CaptureMaxRenderRows)
	if matched != 0 || len(visible) != 0 {
		t.Fatalf("DNS filter with port query matched %d visible %d, want 0", matched, len(visible))
	}
	visible, matched = gr53CaptureVisibleRecords(dns, "search.example", gr53CaptureMaxRenderRows)
	if matched != 1 || len(visible) != 1 || visible[0].ID != 4 {
		t.Fatalf("DNS filter with DNS query = %d/%d, want flow 4", matched, len(visible))
	}

	// gr62cMatches itself ignores case and surrounding spaces.
	for _, q := range []string{" 422 ", "HTTP 422", "api.EXAMPLE.test:8080"} {
		if !gr62cMatches(records[1], q) {
			t.Fatalf("gr62cMatches missed %q", q)
		}
	}
	if gr62cMatches(records[1], "GET /list") {
		t.Fatal("gr62cMatches matched another flow's path")
	}
}

func TestGR62CSearchUIAndOfflineFiltering(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR62 Search UI")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	ctrl.refreshInterval = 15 * time.Millisecond
	records := gr62cTestRecords()
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		return newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
			State:      capture.Running,
			ListenAddr: cfg.ListenAddr(),
			Records:    records,
		}), nil
	}
	w.do(func() { a.GR53CaptureStart() })
	gr53CaptureWaitCond(t, w, "running search session", func() bool {
		return ctrl.displayState() == capture.Running
	})

	tt := ui.NewTester(w.view(a), 1240, 900)
	tt.Frame()
	for _, want := range []string{"GET /search", "GET /error", "GET /list"} {
		if !tt.HasText(want) {
			t.Fatalf("missing summary %q; texts=%v", want, tt.Texts())
		}
	}

	// Search by path: only the error flow remains, and the total is reported.
	w.do(func() { ctrl.filterText = " /ERROR " })
	tt.Frame()
	if !tt.HasText("GET /error") || tt.HasText("GET /search") || tt.HasText("GET /list") {
		t.Fatalf("path filter did not narrow to /error; texts=%v", tt.Texts())
	}
	if !tt.HasText(fmt.Sprintf(m.FilteredSummaryFmt, 1)) {
		t.Fatalf("missing filtered total 1; texts=%v", tt.Texts())
	}

	// Search by status code.
	w.do(func() { ctrl.filterText = "422" })
	tt.Frame()
	if !tt.HasText("GET /error") || tt.HasText("GET /search") {
		t.Fatalf("status filter did not narrow to 422; texts=%v", tt.Texts())
	}

	// Port search returns all three proxy flows.
	w.do(func() { ctrl.filterText = "8080" })
	tt.Frame()
	for _, want := range []string{"GET /search", "GET /error", "GET /list"} {
		if !tt.HasText(want) {
			t.Fatalf("port filter missing %q; texts=%v", want, tt.Texts())
		}
	}

	// The DNS protocol filter intersects with the port search: zero rows, with
	// the reset action still available.
	w.do(func() {
		ctrl.appFilterIndex = indexOfAppProto(capture.AppDNS)
		ctrl.filterText = "8080"
	})
	tt.Frame()
	if !tt.HasText(m.NoMatchingRecords) {
		t.Fatalf("missing no-match hint; texts=%v", tt.Texts())
	}
	if err := tt.Click(m.ClearFilter); err != nil {
		t.Fatalf("reset filters: %v", err)
	}
	tt.Frame()
	if ctrl.filterText != "" || ctrl.appFilterIndex != 0 {
		t.Fatalf("reset left filter=%q app=%d", ctrl.filterText, ctrl.appFilterIndex)
	}
	if !tt.HasText("GET /search") || !tt.HasText("GET /error") || !tt.HasText("GET /list") {
		t.Fatalf("reset did not restore rows; texts=%v", tt.Texts())
	}

	// Offline browsing uses the same matcher on the archive records.
	w.do(func() {
		ctrl.archive = &capture.CaptureArchive{Name: "offline.pcap", Records: records}
		ctrl.filterText = "/list"
	})
	tt.Frame()
	if !tt.HasText(m.OfflineBadge) || !tt.HasText("GET /list") || tt.HasText("GET /error") {
		t.Fatalf("offline filter failed; texts=%v", tt.Texts())
	}
	w.do(func() {
		ctrl.archive = nil
		ctrl.filterText = ""
	})
	tt.Frame()
}

func TestGR62CCaptureAccessSummaryLifecycle(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "GR62 Access "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m := a.gr53CaptureMsg()
			m2 := a.gr62cMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			tt := ui.NewTester(w.view(a), 1240, 900)
			tt.Frame()

			// Idle proxy draft: mode and configured port are shown, but the
			// configured port is not painted as a live listen address.
			for _, want := range []string{
				m.ModeProxy, m.StateIdle, fmt.Sprintf(m2.ConfiguredPortFmt, "8080"),
				m2.NoRecordsProxy, m.NoRecords, m2.DensityCompact, m2.DensityComfortable,
			} {
				if !tt.HasText(want) {
					t.Fatalf("idle header missing %q; texts=%v", want, tt.Texts())
				}
			}
			if tt.HasText(fmt.Sprintf(m.ListenAddrActiveFmt, "127.0.0.1:8080")) || tt.HasText(m.CopyAddr) {
				t.Fatalf("idle draft faked a live address; texts=%v", tt.Texts())
			}

			// Running proxy: the real snapshot address and its copy action.
			ctrl.refreshInterval = 15 * time.Millisecond
			ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
				return newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
					State:      capture.Running,
					ListenAddr: "127.0.0.1:8080",
				}), nil
			}
			w.do(func() { a.GR53CaptureStart() })
			gr53CaptureWaitCond(t, w, "running access summary", func() bool {
				return ctrl.displayState() == capture.Running
			})
			tt.Frame()
			if !tt.HasText(m.StateRunning) || !tt.HasText(fmt.Sprintf(m.ListenAddrActiveFmt, "127.0.0.1:8080")) {
				t.Fatalf("running header missing state or address; texts=%v", tt.Texts())
			}
			if tt.HasText(fmt.Sprintf(m2.ConfiguredPortFmt, "8080")) {
				t.Fatalf("running header showed the configured port; texts=%v", tt.Texts())
			}
			if err := tt.Click(m.CopyAddr); err != nil {
				t.Fatalf("copy listen address: %v", err)
			}
			if got := tt.Clipboard(); got != "127.0.0.1:8080" {
				t.Fatalf("copied %q, want the real listen address", got)
			}

			// Stopped: the live address and copy action are withdrawn.
			w.do(func() { a.GR53CaptureStop() })
			gr53CaptureWaitCond(t, w, "stopped access summary", func() bool {
				return ctrl.session == nil && ctrl.displayState() == capture.Stopped
			})
			tt.Frame()
			if tt.HasText(fmt.Sprintf(m.ListenAddrActiveFmt, "127.0.0.1:8080")) || tt.HasText(m.CopyAddr) {
				t.Fatalf("stopped header kept the live address; texts=%v", tt.Texts())
			}
			if !tt.HasText(fmt.Sprintf(m2.ConfiguredPortFmt, "8080")) {
				t.Fatalf("stopped header lost the configured port; texts=%v", tt.Texts())
			}

			// TUN and passive have no proxy address; the empty list explains
			// their own next step instead.
			w.do(func() { a.GR53CaptureSetMode(capture.ModeTUN) })
			tt.Frame()
			if !tt.HasText(m.ModeTUN) || tt.HasText(fmt.Sprintf(m2.ConfiguredPortFmt, "8080")) ||
				!tt.HasText(m2.NoRecordsTUN) {
				t.Fatalf("TUN header/hint wrong; texts=%v", tt.Texts())
			}
			w.do(func() { a.GR53CaptureSetMode(capture.ModePassive) })
			tt.Frame()
			if !tt.HasText(m.ModePassive) || !tt.HasText(m2.NoRecordsPassive) {
				t.Fatalf("passive header/hint wrong; texts=%v", tt.Texts())
			}
			if tt.HasText(fmt.Sprintf(m.ListenAddrActiveFmt, "127.0.0.1:8080")) {
				t.Fatalf("non-proxy mode kept a proxy address; texts=%v", tt.Texts())
			}
		})
	}
}

func TestGR62CCompactDensityAndDockGeometry(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR62 Geometry")
	m := a.gr53CaptureMsg()
	m2 := a.gr62cMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	records := make([]capture.Record, 0, 6)
	for i := 0; i < 6; i++ {
		records = append(records, capture.Record{
			ID: uint64(i + 1), Started: now.Add(time.Duration(i) * time.Second),
			Duration: 15 * time.Millisecond,
			Mode:     capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
			AppProto: capture.AppHTTP, Target: fmt.Sprintf("api-%02d.example:8080", i), StatusCode: 200,
			Sniff: &capture.SniffInfo{
				Proto: capture.AppHTTP, Method: "GET", Path: fmt.Sprintf("/item/%d", i),
				Summary: fmt.Sprintf("GET /item/%d", i),
			},
		})
	}
	w.do(func() {
		ctrl.snapshot = capture.Snapshot{
			State: capture.Running, ListenAddr: "127.0.0.1:8080", Records: records,
		}
		ctrl.selFlow = records[0]
		ctrl.hasSelFlow = true
	})

	var splitRect, recordsRect, inspectRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		w.do(func() {
			a.View(c)
			splitRect = ctrl.dockSplitRef.Bounds(c)
			recordsRect = ctrl.recordsPaneRef.Bounds(c)
			inspectRect = ctrl.inspectPaneRef.Bounds(c)
		})
	}, 1320, 860)
	// The splitter measures the frame it committed, so read the second frame.
	tt.Frame()
	tt.Frame()
	if splitRect.H <= 0 || recordsRect.H <= 0 || inspectRect.H <= 0 {
		t.Fatalf("dock split not measured: split=%+v records=%+v inspect=%+v",
			splitRect, recordsRect, inspectRect)
	}
	if ctrl.density != 0 {
		t.Fatalf("factory density = %d, want compact", ctrl.density)
	}
	if recordsRect.H < gr62cMinRecordsPaneHeight-0.5 {
		t.Fatalf("record pane %g DIP cannot hold five compact rows (%g)",
			recordsRect.H, gr62cMinRecordsPaneHeight)
	}
	if inspectRect.H < gr62cMinDetailPaneHeight-0.5 {
		t.Fatalf("detail pane %g DIP below the %g minimum", inspectRect.H, gr62cMinDetailPaneHeight)
	}
	if recordsRect.Y+recordsRect.H > inspectRect.Y+0.5 {
		t.Fatalf("panes overlap: records=%+v inspect=%+v", recordsRect, inspectRect)
	}
	if inspectRect.Y+inspectRect.H > splitRect.Y+splitRect.H+0.5 ||
		splitRect.Y+splitRect.H > 860.5 {
		t.Fatalf("dock split outside the window: split=%+v inspect=%+v", splitRect, inspectRect)
	}
	if ctrl.dockPct != gr62cDefaultDockPct {
		t.Fatalf("layout clamp rewrote the preference: %g", ctrl.dockPct)
	}

	// The explicit switch changes the real row layout and is not forced back.
	if err := tt.Click(m2.DensityComfortable); err != nil {
		t.Fatalf("switch to comfortable rows: %v", err)
	}
	tt.Frame()
	if ctrl.density != 1 {
		t.Fatalf("density after comfortable click = %d", ctrl.density)
	}
	if !tt.HasText(m.ExitTagPrefix) {
		t.Fatalf("comfortable rows lost the exit tag; texts=%v", tt.Texts())
	}
	if err := tt.Click(m2.DensityCompact); err != nil {
		t.Fatalf("switch back to compact rows: %v", err)
	}
	tt.Frame()
	if ctrl.density != 0 || tt.HasText(m.ExitTagPrefix) {
		t.Fatalf("compact rows did not return: density=%d texts=%v", ctrl.density, tt.Texts())
	}

	// The clamp helper holds both minimums when there is room and falls back
	// to an even split when the window is too short for both.
	eff := gr62cClampDockPct(gr62cDefaultDockPct, 540)
	pane := float32(539)
	recordPane := eff / 100 * pane
	detailPane := pane - recordPane
	if recordPane < gr62cMinRecordsPaneHeight-0.01 || detailPane < gr62cMinDetailPaneHeight-0.01 {
		t.Fatalf("clamped 540 split = %g%% (records %g, detail %g)", eff, recordPane, detailPane)
	}
	if got := gr62cClampDockPct(gr62cDefaultDockPct, 400); got != 50 {
		t.Fatalf("short-window fallback = %g, want 50", got)
	}
	if got := gr62cClampDockPct(5, 0); got != gr62cMinDockPct {
		t.Fatalf("low preference = %g, want %g", got, gr62cMinDockPct)
	}
	if got := gr62cApplyDockMove(gr62cDefaultDockPct, 40, 50); got != gr62cDefaultDockPct+10 {
		t.Fatalf("divider delta = %g, want %g", got, gr62cDefaultDockPct+10)
	}
}

func TestGR62COpenInRequestsHeaderGuardAndState(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, ps, w := openGR53CaptureTestProject(t, "GR62 Replay "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m := a.gr53CaptureMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			ctrl.refreshInterval = 15 * time.Millisecond
			now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
			httpRec := capture.Record{
				ID: 7, Started: now, Duration: 20 * time.Millisecond,
				Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
				AppProto: capture.AppHTTP, Target: "api.example.com:80", StatusCode: 200,
				Sniff: &capture.SniffInfo{
					Proto: capture.AppHTTP, Host: "api.example.com",
					Method: "GET", Path: "/v1/items", Summary: "GET /v1/items",
				},
			}
			connRec := capture.Record{
				ID: 8, Started: now.Add(time.Second), Duration: 30 * time.Millisecond,
				Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.CONNECT,
				Target: "secure.example.net:443",
				Sniff: &capture.SniffInfo{
					Proto: capture.AppHTTPS, SNI: "secure.example.net", ALPN: "h2",
					Summary: "SNI: secure.example.net · h2",
				},
			}
			tcpRec := capture.Record{
				ID: 9, Started: now.Add(2 * time.Second),
				Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.TCP,
				AppProto: capture.AppTCP, Target: "10.0.0.9:9000",
			}
			exchange := &capture.HTTPExchange{
				FlowID: 7, Scheme: "http", Method: "GET", Host: "api.example.com",
				Path: "/v1/items", URL: "http://api.example.com/v1/items", Proto: "HTTP/1.1",
				RequestHeaders: []capture.HTTPHeader{{Name: "X-Demo", Value: "1"}},
				StatusCode:     200, StatusText: "OK",
				ResponseBody: []byte("ok"),
			}
			// Even a stray exchange on an encrypted tunnel must not expose the
			// replay action.
			connExchange := &capture.HTTPExchange{
				FlowID: 8, Scheme: "https", Method: "GET", Host: "secure.example.net",
				Path: "/", URL: "https://secure.example.net/", Proto: "HTTP/1.1",
			}
			var stub *gr53CaptureTestStubSession
			ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
				stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
					State: capture.Running, ListenAddr: cfg.ListenAddr(),
					Records: []capture.Record{httpRec, connRec, tcpRec},
				})
				stub.setInspectData([]capture.PacketRecord{gr62cTestHTTPPacket(7)},
					map[uint64]*capture.HTTPExchange{7: exchange, 8: connExchange})
				return stub, nil
			}
			w.do(func() { a.GR53CaptureStart() })
			gr53CaptureWaitCond(t, w, "running replay session", func() bool {
				return ctrl.displayState() == capture.Running
			})

			tt := ui.NewTester(w.view(a), 1320, 860)
			tt.Frame()
			if err := tt.Click(httpRec.Target); err != nil {
				t.Fatalf("select plaintext flow: %v", err)
			}
			w.do(func() { ctrl.packetTab = 2 })
			tt.Frame()
			if n := gr62cCountExactText(tt, m.InspectOpenInRequests); n != 1 {
				t.Fatalf("plaintext flow shows %d replay actions, want exactly 1; texts=%v",
					n, tt.Texts())
			}

			// An encrypted tunnel never offers the handoff, even with captured
			// plaintext present in the stub.
			if err := tt.Click(connRec.Target); err != nil {
				t.Fatalf("select CONNECT flow: %v", err)
			}
			tt.Frame()
			if n := gr62cCountExactText(tt, m.InspectOpenInRequests); n != 0 {
				t.Fatalf("encrypted flow shows %d replay actions; texts=%v", n, tt.Texts())
			}

			// A flow without any plaintext exchange offers nothing.
			if err := tt.Click(tcpRec.Target); err != nil {
				t.Fatalf("select TCP flow: %v", err)
			}
			tt.Frame()
			if n := gr62cCountExactText(tt, m.InspectOpenInRequests); n != 0 {
				t.Fatalf("packet-only flow shows %d replay actions; texts=%v", n, tt.Texts())
			}

			// The handoff in the fixed title area creates only an unsaved draft
			// and returns to Requests; the filter and selection survive.
			if err := tt.Click(httpRec.Target); err != nil {
				t.Fatalf("reselect plaintext flow: %v", err)
			}
			w.do(func() { ctrl.filterText = "/v1/items" })
			tt.Frame()
			beforeReqs := len(ps.project.Requests)
			if err := tt.Click(m.InspectOpenInRequests); err != nil {
				t.Fatalf("open captured exchange in Requests: %v", err)
			}
			tt.Frame()
			if a.captureSelected() {
				t.Fatal("Open in Requests did not return to the Requests page")
			}
			if len(ps.tabs) == 0 {
				t.Fatal("Open in Requests did not create a draft tab")
			}
			tab := ps.tabs[len(ps.tabs)-1]
			if tab.Kind != "request" || tab.Method != "GET" || tab.URL != exchange.URL ||
				!tab.Dirty || tab.Entry == nil || tab.Entry.Request == nil {
				t.Fatalf("draft tab = %+v", tab)
			}
			if tab.Resp != nil {
				t.Fatal("Open in Requests sent the draft instead of leaving it unsent")
			}
			if len(ps.project.Requests) != beforeReqs {
				t.Fatal("Open in Requests modified the project's requests")
			}
			if ps.project.Store != nil && ps.project.Store.Exists(tab.Entry.RelPath) {
				t.Fatalf("draft wrote %q before an explicit save", tab.Entry.RelPath)
			}
			if _, err := requestFromTab(tab); err != nil {
				t.Fatalf("draft tab cannot be sent/saved: %v", err)
			}

			a.GR53OpenCapture()
			tt.Frame()
			if ctrl.filterText != "/v1/items" || !ctrl.hasSelFlow || ctrl.selFlow.ID != httpRec.ID {
				t.Fatalf("return lost filter/selection: filter=%q sel=%+v has=%v",
					ctrl.filterText, ctrl.selFlow, ctrl.hasSelFlow)
			}
		})
	}
}

func TestGR62CCaptureHeaderNarrowBilingual(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "GR62 Narrow "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m := a.gr53CaptureMsg()
			m2 := a.gr62cMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			w.do(func() {
				ctrl.snapshot = capture.Snapshot{State: capture.Running, ListenAddr: "127.0.0.1:8080"}
			})
			tt := ui.NewTester(w.view(a), 540, 680)
			tt.Frame()
			for _, want := range []string{
				m.ModeProxy, m.StateRunning, fmt.Sprintf(m.ListenAddrActiveFmt, "127.0.0.1:8080"),
				m.FilterPlaceholder, m2.DensityCompact, m2.DensityComfortable, m.NoRecords,
			} {
				if !tt.HasText(want) {
					t.Fatalf("narrow header missing %q; texts=%v", want, tt.Texts())
				}
			}
			for _, label := range []string{m.CopyAddr, m.ModeProxy, m2.DensityCompact, m2.DensityComfortable} {
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > 540 || r.Y+r.H > 680 {
					t.Fatalf("%s narrow control outside viewport: label=%q rect=%+v", lang, label, r)
				}
			}
			if err := tt.Click(m.CopyAddr); err != nil {
				t.Fatalf("narrow copy address: %v", err)
			}
			if got := tt.Clipboard(); got != "127.0.0.1:8080" {
				t.Fatalf("narrow copied %q", got)
			}
			// An idle draft degrades to the configured port on the same row.
			w.do(func() { ctrl.snapshot = capture.Snapshot{} })
			tt.Frame()
			if !tt.HasText(fmt.Sprintf(m2.ConfiguredPortFmt, "8080")) ||
				tt.HasText(fmt.Sprintf(m.ListenAddrActiveFmt, "127.0.0.1:8080")) {
				t.Fatalf("%s idle narrow access summary wrong; texts=%v", lang, tt.Texts())
			}
		})
	}
}

// gr62cTestHTTPPacket is one plaintext HTTP packet so the detail panel opens on
// its overview tab instead of the packet-less HTTP-only branch.
func gr62cTestHTTPPacket(flowID uint64) capture.PacketRecord {
	return capture.PacketRecord{
		Seq: 1, FlowID: flowID,
		Timestamp: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Direction: capture.DirUp,
		Src:       "10.0.0.2:52000", Dst: "93.184.216.34:80",
		L4Proto: capture.TCP, AppProto: capture.AppHTTP,
		TotalLen: 100, CapturedLen: 44, TCPFlags: 0x18,
		Raw:     []byte("GET /v1/items HTTP/1.1\r\nHost: api.example.com\r\n\r\n"),
		Summary: "PSH,ACK",
	}
}

// gr62cCountExactText counts exact label texts in one committed frame. Each
// button contributes its own single visible label.
func gr62cCountExactText(tt *ui.Tester, label string) int {
	n := 0
	for _, text := range tt.Texts() {
		if text == label {
			n++
		}
	}
	return n
}

// indexOfAppProto returns the position of proto in the capture app filter.
func indexOfAppProto(proto capture.AppProto) int {
	for i, p := range gr59CaptureAppFilters {
		if p == proto {
			return i
		}
	}
	return 0
}
