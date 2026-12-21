package desktop

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

func gr63TestRecords() []capture.Record {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	return []capture.Record{
		{
			ID: 1, Started: base.Add(1 * time.Second), Duration: 12 * time.Millisecond,
			Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.CONNECT,
			AppProto: capture.AppHTTPS, Target: "api.example.test:443",
			Sniff: nil, // No visible handshake metadata; SNI must never guess from Target.
		},
		{
			ID: 2, Started: base.Add(2 * time.Second), Duration: 14 * time.Millisecond,
			Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.CONNECT,
			AppProto: capture.AppHTTPS, Target: "api.example.test:443",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppHTTPS, Version: "TLS 1.3", SNI: "alpha.example.test", ALPN: "h2",
				Summary: "TLS 1.3 · alpha.example.test (h2)",
			},
		},
		{
			ID: 3, Started: base.Add(3 * time.Second), Duration: 16 * time.Millisecond,
			Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.CONNECT,
			AppProto: capture.AppHTTPS, Target: "api.example.test:443",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppHTTPS, Version: "TLS 1.2", SNI: "beta.example.test", ALPN: "http/1.1",
				Summary: "TLS 1.2 · beta.example.test (http/1.1)",
			},
		},
		{
			ID: 4, Started: base.Add(4 * time.Second), Duration: 18 * time.Millisecond,
			Mode: capture.ModeTUN, Exit: capture.Direct, Protocol: capture.UDP,
			AppProto: capture.AppQUIC, Target: "[2001:db8::1]:443",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppQUIC, Version: "QUIC v1", SNI: "quic.example.test", ALPN: "h3",
				Summary: "QUIC v1 · quic.example.test (h3)",
			},
		},
		{
			ID: 5, Started: base.Add(5 * time.Second), Duration: 20 * time.Millisecond,
			Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
			AppProto: capture.AppHTTP, Target: "edge.example.test:8080", StatusCode: 200,
			Sniff: &capture.SniffInfo{
				Proto: capture.AppHTTP, Version: "HTTP/1.1", Host: "api.example.test",
				Method: "GET", Path: "/v1/Items", Summary: "GET /v1/Items",
			},
		},
		{
			ID: 6, Started: base.Add(6 * time.Second), Duration: 22 * time.Millisecond,
			Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
			AppProto: capture.AppHTTP, Target: "edge.example.test:80", StatusCode: 422,
			Sniff: &capture.SniffInfo{
				Proto: capture.AppHTTP, Version: "HTTP/1.1", Host: "orders.example.test",
				Method: "POST", Path: "/v1/orders", Summary: "POST /v1/orders",
			},
		},
		{
			ID: 7, Started: base.Add(7 * time.Second), Duration: 4 * time.Millisecond,
			Mode: capture.ModeTUN, Exit: capture.Direct, Protocol: capture.UDP,
			AppProto: capture.AppDNS, Target: "192.0.2.53:53",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppDNS, Version: "DNS", DNSType: "A", DNSQuery: "api.example.test",
				Summary: "DNS A api.example.test",
			},
		},
		{
			ID: 8, Started: base.Add(8 * time.Second), Duration: 5 * time.Millisecond,
			Mode: capture.ModeTUN, Exit: capture.Direct, Protocol: capture.UDP,
			AppProto: capture.AppDNS, Target: "192.0.2.53:53",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppDNS, Version: "DNS", DNSType: "AAAA", DNSQuery: "v6.example.test",
				Summary: "DNS AAAA v6.example.test",
			},
		},
		{
			ID: 9, Started: base.Add(9 * time.Second), Duration: 8 * time.Millisecond,
			Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.CONNECT,
			AppProto: capture.AppHTTPS, Target: "api.example.test:443",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppHTTPS, Version: "TLS 1.3", SNI: "",
				Summary: "api.example.test", // Summary echoes target but SNI itself is missing.
			},
		},
		{
			ID: 10, Started: base.Add(10 * time.Second), Duration: 9 * time.Millisecond,
			Mode: capture.ModeTUN, Exit: capture.Direct, Protocol: capture.TCP,
			AppProto: capture.AppTCP, Target: "2001:db8::1:443", // Unbracketed IPv6 is malformed for SplitHostPort.
			Sniff: &capture.SniffInfo{
				Proto: capture.AppUnknown, SNI: "ghost.example.test", Host: "ghost.example.test",
			},
		},
		{
			ID: 11, Started: base.Add(11 * time.Second), Duration: 7 * time.Millisecond,
			Mode: capture.ModeTUN, Exit: capture.Direct, Protocol: capture.Protocol(""),
			AppProto: capture.AppUnknown, Target: "unknown.example.test:0",
			Sniff: &capture.SniffInfo{
				Proto: capture.AppUnknown, SNI: "unknown.example.test", Method: "GET", DNSType: "A",
			},
		},
	}
}

func gr63RecordIDs(recs []capture.Record) []uint64 {
	ids := make([]uint64, len(recs))
	for i, r := range recs {
		ids[i] = r.ID
	}
	return ids
}

func TestGR63SearchFieldsTableAndNormalization(t *testing.T) {
	allFields := gr63SearchFieldsForApp(capture.AppUnknown)
	if len(allFields) != 12 {
		t.Fatalf("AppUnknown fields = %d, want 12: %v", len(allFields), allFields)
	}
	// Mutating the returned slice must not corrupt package tables.
	allFields[0] = gr63FieldDNSType
	if gr63SearchFieldsForApp(capture.AppUnknown)[0] != gr63FieldAll {
		t.Fatal("gr63SearchFieldsForApp aliased the shared slice")
	}

	wantByApp := map[capture.AppProto][]gr63SearchField{
		capture.AppHTTP:  {gr63FieldAll, gr63FieldTarget, gr63FieldPort, gr63FieldHost, gr63FieldMethod, gr63FieldPath, gr63FieldStatus},
		capture.AppHTTPS: {gr63FieldAll, gr63FieldTarget, gr63FieldPort, gr63FieldSNI, gr63FieldALPN, gr63FieldVersion},
		capture.AppQUIC:  {gr63FieldAll, gr63FieldTarget, gr63FieldPort, gr63FieldSNI, gr63FieldALPN, gr63FieldVersion},
		capture.AppDNS:   {gr63FieldAll, gr63FieldTarget, gr63FieldPort, gr63FieldDNSQuery, gr63FieldDNSType},
		capture.AppTCP:   {gr63FieldAll, gr63FieldTarget, gr63FieldPort},
		capture.AppUDP:   {gr63FieldAll, gr63FieldTarget, gr63FieldPort},
	}
	for app, want := range wantByApp {
		got := gr63SearchFieldsForApp(app)
		if !slices.Equal(got, want) {
			t.Fatalf("fields(%q) = %v, want %v", app, got, want)
		}
	}

	// Normalization preserves compatible fields and falls back to general
	// search for incompatible or invalid enum values.
	if got := gr63NormalizeSearchField(capture.AppQUIC, gr63FieldSNI); got != gr63FieldSNI {
		t.Fatalf("HTTPS->QUIC SNI got %v, want SNI", got)
	}
	if got := gr63NormalizeSearchField(capture.AppUnknown, gr63FieldDNSType); got != gr63FieldDNSType {
		t.Fatalf("All DNSType got %v, want DNSType", got)
	}
	if got := gr63NormalizeSearchField(capture.AppHTTP, gr63FieldSNI); got != gr63FieldAll {
		t.Fatalf("HTTP SNI got %v, want All", got)
	}
	if got := gr63NormalizeSearchField(capture.AppTCP, gr63FieldMethod); got != gr63FieldAll {
		t.Fatalf("TCP Method got %v, want All", got)
	}
	if got := gr63NormalizeSearchField(capture.AppHTTPS, gr63SearchField(999)); got != gr63FieldAll {
		t.Fatalf("invalid field got %v, want All", got)
	}
	if got := gr63NormalizeSearchField(capture.AppHTTPS, gr63SearchField(-1)); got != gr63FieldAll {
		t.Fatalf("negative field got %v, want All", got)
	}
}

func TestGR63SearchMatchingTable(t *testing.T) {
	records := gr63TestRecords()
	tests := []struct {
		name    string
		app     capture.AppProto
		field   gr63SearchField
		query   string
		wantIDs []uint64
	}{
		{"empty query keeps all records", capture.AppUnknown, gr63FieldSNI, "   ", []uint64{11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}},
		{"empty query keeps protocol filter", capture.AppDNS, gr63FieldDNSType, "", []uint64{8, 7}},
		{"SNI excludes nil sniff and empty SNI with matching target", capture.AppHTTPS, gr63FieldSNI, "api.example.test", []uint64{}},
		{"SNI distinguishes same target records", capture.AppHTTPS, gr63FieldSNI, "ALPHA.EXAMPLE", []uint64{2}},
		{"SNI matches beta only", capture.AppHTTPS, gr63FieldSNI, "beta", []uint64{3}},
		{"SNI matches QUIC metadata", capture.AppQUIC, gr63FieldSNI, "QUIC.EXAMPLE", []uint64{4}},
		{"SNI ignores unknown protocol sniff", capture.AppUnknown, gr63FieldSNI, "unknown.example", []uint64{}},
		{"SNI ignores TCP even if sniff has SNI", capture.AppUnknown, gr63FieldSNI, "ghost.example", []uint64{}},
		{"ALPN case-insensitive substring", capture.AppUnknown, gr63FieldALPN, "H3", []uint64{4}},
		{"ALPN excludes missing", capture.AppHTTPS, gr63FieldALPN, "http/", []uint64{3}},
		{"Version matches TLS and QUIC only", capture.AppUnknown, gr63FieldVersion, "tls 1.3", []uint64{9, 2}},
		{"Version does not match HTTP version", capture.AppUnknown, gr63FieldVersion, "HTTP/1.1", []uint64{}},
		{"Host matches HTTP Host not Target or SNI", capture.AppUnknown, gr63FieldHost, "API.EXAMPLE.TEST", []uint64{5}},
		{"Host ignores non-HTTP records", capture.AppUnknown, gr63FieldHost, "ghost.example", []uint64{}},
		{"Method exact case-insensitive", capture.AppHTTP, gr63FieldMethod, " get ", []uint64{5}},
		{"Method rejects partial prefix", capture.AppHTTP, gr63FieldMethod, "GE", []uint64{}},
		{"Method ignores unknown protocol", capture.AppUnknown, gr63FieldMethod, "GET", []uint64{5}},
		{"Path case-insensitive substring", capture.AppHTTP, gr63FieldPath, "/v1/items", []uint64{5}},
		{"Status exact match", capture.AppHTTP, gr63FieldStatus, "422", []uint64{6}},
		{"Status rejects partial prefix", capture.AppHTTP, gr63FieldStatus, "42", []uint64{}},
		{"Status rejects leading zero", capture.AppHTTP, gr63FieldStatus, "0200", []uint64{}},
		{"Status rejects HTTP prefix text", capture.AppHTTP, gr63FieldStatus, "HTTP 200", []uint64{}},
		{"Status rejects out-of-range zero", capture.AppUnknown, gr63FieldStatus, "0", []uint64{}},
		{"DNS query case-insensitive substring", capture.AppDNS, gr63FieldDNSQuery, "API.EXAMPLE", []uint64{7}},
		{"DNS type A excludes AAAA", capture.AppDNS, gr63FieldDNSType, "a", []uint64{7}},
		{"DNS type AAAA exact match", capture.AppDNS, gr63FieldDNSType, "aaaa", []uint64{8}},
		{"DNS type ignores unknown protocol", capture.AppUnknown, gr63FieldDNSType, "A", []uint64{7}},
		{"Port exact 80 excludes 8080", capture.AppUnknown, gr63FieldPort, "80", []uint64{6}},
		{"Port matches bracketed IPv6 and rejects unbracketed", capture.AppUnknown, gr63FieldPort, "443", []uint64{9, 4, 3, 2, 1}},
		{"Port rejects zero query", capture.AppUnknown, gr63FieldPort, "0", []uint64{}},
		{"Port rejects leading zero query", capture.AppUnknown, gr63FieldPort, "080", []uint64{}},
		{"Port rejects overflow query", capture.AppUnknown, gr63FieldPort, "65536", []uint64{}},
		{"Port rejects malformed query", capture.AppUnknown, gr63FieldPort, "abc", []uint64{}},
		{"Target matches bracketed IPv6 text", capture.AppUnknown, gr63FieldTarget, "2001:db8::1", []uint64{10, 4}},
		{"General preserves substring summary search", capture.AppUnknown, gr63FieldAll, "80", []uint64{6, 5}},
		{"Invalid field falls back to general search", capture.AppUnknown, gr63SearchField(999), "GET /v1/items", []uint64{5}},
		{"Malformed target port rejected cleanly", capture.AppUnknown, gr63FieldPort, "8080", []uint64{5}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := gr59FilterRecordsByApp(records, tc.app)
			visible, matched := gr63CaptureVisibleRecordsForField(pool, tc.query, tc.field, gr53CaptureMaxRenderRows)
			if matched != len(tc.wantIDs) {
				t.Fatalf("matched=%d visible=%v, want %d (%v)", matched, gr63RecordIDs(visible), len(tc.wantIDs), tc.wantIDs)
			}
			if !slices.Equal(gr63RecordIDs(visible), tc.wantIDs) {
				t.Fatalf("visible IDs=%v, want %v", gr63RecordIDs(visible), tc.wantIDs)
			}
		})
	}
}

func TestGR63PortAndStatusParsers(t *testing.T) {
	for _, tc := range []struct {
		target string
		want   int
		ok     bool
	}{
		{"api.example.test:443", 443, true},
		{"[2001:db8::1]:443", 443, true},
		{"[::1]:8080", 8080, true},
		{"2001:db8::1:443", 0, false},
		{"[2001:db8::1", 0, false},
		{":443", 0, false},
		{"api.example.test:0", 0, false},
		{"api.example.test:080", 0, false},
		{"api.example.test:65536", 0, false},
		{"api.example.test:abc", 0, false},
		{"api.example.test:", 0, false},
		{"api.example.test", 0, false},
		{"", 0, false},
	} {
		got, ok := gr63TargetPort(tc.target)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("gr63TargetPort(%q) = (%d, %v), want (%d, %v)", tc.target, got, ok, tc.want, tc.ok)
		}
	}

	for _, tc := range []struct {
		raw  string
		want int
		ok   bool
	}{
		{"100", 100, true},
		{"200", 200, true},
		{"599", 599, true},
		{"099", 0, false},
		{"600", 0, false},
		{"99", 0, false},
		{"0200", 0, false},
		{"20a", 0, false},
		{"", 0, false},
	} {
		got, ok := gr63ParseStatus(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("gr63ParseStatus(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestGR63ControllerProtocolSwitchResetAndOfflineCap(t *testing.T) {
	ctrl := newGR53CaptureController()
	ctrl.filterText = "example.test"
	ctrl.setAppFilterIndex(indexOfAppProto(capture.AppHTTPS))
	ctrl.setSearchField(gr63FieldSNI)

	// HTTPS -> QUIC keeps SNI and filterText.
	ctrl.setAppFilterIndex(indexOfAppProto(capture.AppQUIC))
	if ctrl.selectedSearchField() != gr63FieldSNI || ctrl.filterText != "example.test" {
		t.Fatalf("HTTPS->QUIC lost SNI or text: field=%v text=%q", ctrl.selectedSearchField(), ctrl.filterText)
	}
	// QUIC -> All keeps SNI and filterText.
	ctrl.setAppFilterIndex(indexOfAppProto(capture.AppUnknown))
	if ctrl.selectedSearchField() != gr63FieldSNI || ctrl.filterText != "example.test" {
		t.Fatalf("QUIC->All lost SNI or text: field=%v text=%q", ctrl.selectedSearchField(), ctrl.filterText)
	}
	// All -> HTTP resets SNI to general while keeping filterText.
	ctrl.setAppFilterIndex(indexOfAppProto(capture.AppHTTP))
	if ctrl.selectedSearchField() != gr63FieldAll || ctrl.filterText != "example.test" {
		t.Fatalf("All->HTTP got field=%v text=%q, want All/example.test", ctrl.selectedSearchField(), ctrl.filterText)
	}
	// HTTP -> DNS keeps Port while keeping filterText.
	ctrl.setSearchField(gr63FieldPort)
	ctrl.setAppFilterIndex(indexOfAppProto(capture.AppDNS))
	if ctrl.selectedSearchField() != gr63FieldPort || ctrl.filterText != "example.test" {
		t.Fatalf("HTTP->DNS lost Port or text: field=%v text=%q", ctrl.selectedSearchField(), ctrl.filterText)
	}

	// Selecting a field with empty query still enables reset without counting
	// as an active filter.
	ctrl.resetCaptureFilters()
	if ctrl.filterText != "" || ctrl.appFilterIndex != 0 || ctrl.searchField != gr63FieldAll {
		t.Fatalf("reset left state: text=%q app=%d field=%v", ctrl.filterText, ctrl.appFilterIndex, ctrl.searchField)
	}
	ctrl.setSearchField(gr63FieldSNI)
	if ctrl.hasActiveSearchFilters() {
		t.Fatal("field selection with empty text must not mark active filtering")
	}
	if !ctrl.canResetSearchFilters() {
		t.Fatal("field selection with empty text must enable Reset")
	}
	ctrl.resetCaptureFilters()
	if ctrl.searchField != gr63FieldAll || ctrl.canResetSearchFilters() {
		t.Fatalf("reset did not clear field-only state: field=%v", ctrl.searchField)
	}

	// Out-of-range app index and direct incompatible mutation fall back safely.
	ctrl.setAppFilterIndex(99)
	if ctrl.appFilterIndex != 0 {
		t.Fatalf("out-of-range appFilterIndex = %d, want 0", ctrl.appFilterIndex)
	}
	ctrl.setSearchField(gr63FieldSNI)
	ctrl.appFilterIndex = indexOfAppProto(capture.AppTCP)
	if ctrl.selectedSearchField() != gr63FieldAll {
		t.Fatalf("direct TCP mutation kept incompatible field: %v", ctrl.selectedSearchField())
	}

	// Offline records reuse the same matcher, counting before cap and keeping
	// newest-first order.
	base := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	archive := &capture.CaptureArchive{Name: "gr63.pcap"}
	for i := 1; i <= 5; i++ {
		archive.Records = append(archive.Records, capture.Record{
			ID: uint64(i), Started: base.Add(time.Duration(i) * time.Second),
			Protocol: capture.CONNECT, AppProto: capture.AppHTTPS, Target: "shared.example.test:443",
			Sniff: &capture.SniffInfo{Proto: capture.AppHTTPS, SNI: fmt.Sprintf("svc-%d.example.test", i)},
		})
	}
	archive.Records = append(archive.Records, capture.Record{
		ID: 6, Started: base.Add(6 * time.Second),
		Protocol: capture.CONNECT, AppProto: capture.AppHTTPS, Target: "svc-9.example.test:443",
		Sniff: nil,
	})
	vis, matched := gr63CaptureVisibleRecordsForField(archive.Records, "svc-", gr63FieldSNI, 2)
	if matched != 5 || !slices.Equal(gr63RecordIDs(vis), []uint64{5, 4}) {
		t.Fatalf("offline capped SNI = matched %d ids %v, want 5/[5 4]", matched, gr63RecordIDs(vis))
	}
}

func TestGR63SearchMessagesCoverageAndUniqueness(t *testing.T) {
	typ := reflect.TypeOf(gr63SearchMessages{})
	zh := reflect.ValueOf(gr63SearchMessagesZh)
	en := reflect.ValueOf(gr63SearchMessagesEn)
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type.Kind() != reflect.String {
			continue
		}
		if strings.TrimSpace(zh.Field(i).String()) == "" {
			t.Errorf("gr63SearchMessagesZh.%s is empty", f.Name)
		}
		if strings.TrimSpace(en.Field(i).String()) == "" {
			t.Errorf("gr63SearchMessagesEn.%s is empty", f.Name)
		}
	}

	all := gr63SearchFieldsForApp(capture.AppUnknown)
	for _, pair := range []struct {
		name string
		sm   *gr63SearchMessages
		m    *gr53CaptureMessages
	}{
		{"en", &gr63SearchMessagesEn, &gr53CaptureMessagesEn},
		{"zh", &gr63SearchMessagesZh, &gr53CaptureMessagesZh},
	} {
		seen := map[string]gr63SearchField{}
		for _, f := range all {
			label := gr63SearchFieldLabel(pair.sm, f)
			if strings.TrimSpace(label) == "" {
				t.Fatalf("%s empty label for field %v", pair.name, f)
			}
			if prev, dup := seen[label]; dup {
				t.Fatalf("%s duplicate label %q for %v and %v", pair.name, label, prev, f)
			}
			seen[label] = f
			got, ok := gr63SearchFieldByLabel(pair.sm, all, label)
			if !ok || got != f {
				t.Fatalf("%s round-trip %q = (%v, %v), want (%v, true)", pair.name, label, got, ok, f)
			}
			ph := gr63SearchFieldPlaceholder(pair.sm, pair.m, f)
			if strings.TrimSpace(ph) == "" {
				t.Fatalf("%s empty placeholder for field %v", pair.name, f)
			}
			if f == gr63FieldAll && ph != pair.m.FilterPlaceholder {
				t.Fatalf("%s general placeholder %q != %q", pair.name, ph, pair.m.FilterPlaceholder)
			}
		}
		if gr63SearchFieldTooltip(pair.sm, gr63FieldSNI) == "" {
			t.Fatalf("%s missing visible handshake tooltip for SNI", pair.name)
		}
	}
}

func TestGR63SearchBarHelperLayoutAndInteraction(t *testing.T) {
	// Exercise the field selector independently of the record list.
	if w := gr63SearchContentWidth(840, false); w != 503 {
		t.Fatalf("wide 840 content width = %g, want 503", w)
	}
	if w := gr63SearchContentWidth(540, true); w != 512 {
		t.Fatalf("narrow 540 content width = %g, want 512", w)
	}
	if !gr63SearchBarStacksMeta(503, true) || gr63SearchBarStacksMeta(503, false) || gr63SearchBarStacksMeta(983, true) {
		t.Fatal("gr63SearchBarStacksMeta returned wrong decision")
	}

	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "GR63 Search Helper "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m := a.gr53CaptureMsg()
			sm := a.gr63SearchMsg()
			ctrl := newGR53CaptureController()
			records := gr63TestRecords()

			view := func(c *ui.Context) {
				p := uikit.PaletteFor(c.Theme())
				winW, _ := c.Size()
				narrow := winW < 840
				w.do(func() {
					renderBar := func() {
						appFilter := ctrl.selectedAppFilter()
						pool := gr59FilterRecordsByApp(records, appFilter)
						_, matched := gr63CaptureVisibleRecordsForField(pool, ctrl.filterText, ctrl.selectedSearchField(), gr53CaptureMaxRenderRows)
						a.gr63RenderCaptureSearchBar(c, p, m, ctrl, narrow, ctrl.hasActiveSearchFilters(), matched)
					}
					if narrow {
						ui.Column(c).FillWidth().Padding(14).Children(renderBar)
					} else {
						ui.Row(c).FillWidth().Children(func() {
							ui.Box(c).Width(gr60CaptureHistorySidebarWidth).Shrink(0)
							ui.Box(c).Width(1).Shrink(0)
							ui.Column(c).Grow(1).MinWidth(0).Padding(16).Children(renderBar)
						})
					}
				})
			}

			tt := ui.NewTester(view, 1440, 600)
			tt.Frame()
			if !tt.HasText(m.FilterPlaceholder) {
				t.Fatalf("general mode missing FilterPlaceholder; texts=%v", tt.Texts())
			}

			// Select SNI via popup click and confirm Reset appears even while query is empty.
			if err := tt.Click(sm.FieldSelectLabel); err != nil {
				t.Fatalf("open field select: %v", err)
			}
			if err := tt.Click(gr63SearchFieldLabel(sm, gr63FieldSNI)); err != nil {
				t.Fatalf("pick SNI: %v", err)
			}
			tt.Frame()
			if ctrl.selectedSearchField() != gr63FieldSNI {
				t.Fatalf("field = %v, want SNI", ctrl.selectedSearchField())
			}
			if !tt.HasText(sm.PlaceholderSNI) || !tt.HasText(m.ClearFilter) {
				t.Fatalf("SNI state missing placeholder or Reset; texts=%v", tt.Texts())
			}

			// Keyboard navigation on the focused field selector keeps working and preserves filterText.
			w.do(func() { ctrl.filterText = "h2" })
			tt.Frame()
			if err := tt.Click(sm.FieldSelectLabel); err != nil {
				t.Fatalf("reopen field select: %v", err)
			}
			tt.Key(0, ui.KeyDown)
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			if ctrl.selectedSearchField() != gr63FieldALPN || ctrl.filterText != "h2" {
				t.Fatalf("keyboard next field=%v text=%q, want ALPN/h2", ctrl.selectedSearchField(), ctrl.filterText)
			}

			// Reset clears field, text and protocol together.
			w.do(func() {
				ctrl.setAppFilterIndex(indexOfAppProto(capture.AppHTTPS))
			})
			tt.Frame()
			if err := tt.Click(m.ClearFilter); err != nil {
				t.Fatalf("click reset: %v", err)
			}
			tt.Frame()
			if ctrl.filterText != "" || ctrl.appFilterIndex != 0 || ctrl.searchField != gr63FieldAll {
				t.Fatalf("reset left filter=%q app=%d field=%v", ctrl.filterText, ctrl.appFilterIndex, ctrl.searchField)
			}

			// Wide layout stays single-row and preserves GR55's >=700 DIP input width.
			w.do(func() { ctrl.filterText = "target" })
			tt.Frame()
			inRect, okIn := tt.Find(m.FilterPlaceholder)
			resetRect, okReset := tt.Find(m.ClearFilter)
			if !okIn || !okReset || inRect.X < 300 || inRect.W < 700 {
				t.Fatalf("wide input geometry unexpected: input=%+v (%v) reset=%+v (%v)", inRect, okIn, resetRect, okReset)
			}
			if math.Abs(float64(resetRect.Y-inRect.Y)) > 12 {
				t.Fatalf("wide bar wrapped unexpectedly: input=%+v reset=%+v", inRect, resetRect)
			}

			// At 840 DIP (wide with 304 sidebar + 32 padding = 503 content width)
			// count and Reset move to a second row without leaving the viewport.
			tt.SetSize(840, 600)
			tt.Frame()
			inRect, okIn = tt.Find(m.FilterPlaceholder)
			resetRect, okReset = tt.Find(m.ClearFilter)
			countRect, okCount := tt.Find(fmt.Sprintf(m.FilteredSummaryFmt, 0))
			if !okIn || !okReset || !okCount {
				t.Fatalf("840 controls missing: in=%v reset=%v count=%v texts=%v", okIn, okReset, okCount, tt.Texts())
			}
			if resetRect.Y <= inRect.Y || countRect.Y <= inRect.Y {
				t.Fatalf("840 bar did not stack meta row: in=%+v count=%+v reset=%+v", inRect, countRect, resetRect)
			}
			for _, r := range []ui.Rect{inRect, countRect, resetRect} {
				if r.X < 0 || r.X+r.W > 840.5 {
					t.Fatalf("840 control overflowed viewport: %+v", r)
				}
			}

			// Narrow 540 DIP keeps stacked controls inside the viewport too.
			tt.SetSize(540, 600)
			tt.Frame()
			inRect, okIn = tt.Find(m.FilterPlaceholder)
			resetRect, okReset = tt.Find(m.ClearFilter)
			if !okIn || !okReset || resetRect.Y <= inRect.Y || resetRect.X+resetRect.W > 540.5 {
				t.Fatalf("540 narrow bar invalid: in=%+v reset=%+v", inRect, resetRect)
			}
		})
	}
}

func TestGR63SearchInputKeepsFocusAcrossMetaTransitions(t *testing.T) {
	// Standalone helper regression for the GR63-Search focus loss when
	// hasMeta flips false -> true -> false or crosses the 600-DIP stacking
	// threshold within each page layout.
	records := gr63TestRecords()
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		for _, startW := range []int{1440, 840, 540} {
			name := fmt.Sprintf("%s-w%d", lang, startW)
			t.Run(name, func(t *testing.T) {
				a, _, w := openGR53CaptureTestProject(t, "GR63 Focus "+name)
				a.mgr.cfg.cfg.Language = string(lang)
				m := a.gr53CaptureMsg()
				ctrl := newGR53CaptureController()

				view := func(c *ui.Context) {
					p := uikit.PaletteFor(c.Theme())
					winW, _ := c.Size()
					narrow := winW < 840
					w.do(func() {
						renderBar := func() {
							pool := gr59FilterRecordsByApp(records, ctrl.selectedAppFilter())
							_, matched := gr63CaptureVisibleRecordsForField(pool, ctrl.filterText, ctrl.selectedSearchField(), gr53CaptureMaxRenderRows)
							a.gr63RenderCaptureSearchBar(c, p, m, ctrl, narrow, ctrl.hasActiveSearchFilters(), matched)
						}
						if narrow {
							ui.Column(c).FillWidth().Padding(14).Children(renderBar)
						} else {
							ui.Row(c).FillWidth().Children(func() {
								ui.Box(c).Width(gr60CaptureHistorySidebarWidth).Shrink(0)
								ui.Box(c).Width(1).Shrink(0)
								ui.Column(c).Grow(1).MinWidth(0).Padding(16).Children(renderBar)
							})
						}
					})
				}

				tt := ui.NewTester(view, startW, 600)
				tt.Frame()
				if tt.Focused(m.FilterPlaceholder) {
					t.Fatal("search input must not steal focus on initial frame")
				}

				if err := tt.Click(m.FilterPlaceholder); err != nil {
					t.Fatalf("click search input: %v", err)
				}
				tt.Frame()
				if !tt.Focused(m.FilterPlaceholder) {
					t.Fatal("search input did not gain focus after click")
				}

				for _, step := range []struct {
					ch   string
					want string
				}{
					{"a", "a"},
					{"p", "ap"},
					{"i", "api"},
				} {
					tt.Type(step.ch)
					tt.Frame()
					if ctrl.filterText != step.want || !tt.Focused(m.FilterPlaceholder) {
						t.Fatalf("after Type(%q): filterText=%q focused=%v, want %q/true",
							step.ch, ctrl.filterText, tt.Focused(m.FilterPlaceholder), step.want)
					}
				}

				// Confirm expected row topology after meta controls appear.
				inRect, okIn := tt.Find(m.FilterPlaceholder)
				countRect, okCount := tt.Find(fmt.Sprintf(m.FilteredSummaryFmt, 6))
				resetRect, okReset := tt.Find(m.ClearFilter)
				if !okIn || !okCount || !okReset {
					t.Fatalf("meta controls missing after typing api: in=%v count=%v reset=%v texts=%v",
						okIn, okCount, okReset, tt.Texts())
				}
				if startW < 1000 {
					if countRect.Y <= inRect.Y || resetRect.Y <= inRect.Y {
						t.Fatalf("expected stacked meta row at width %d: in=%+v count=%+v reset=%+v",
							startW, inRect, countRect, resetRect)
					}
				} else if math.Abs(float64(resetRect.Y-inRect.Y)) > 12 {
					t.Fatalf("expected single row at width %d: in=%+v reset=%+v", startW, inRect, resetRect)
				}

				// Clear char-by-char via Backspace (hasMeta true -> false) and keep typing.
				for _, want := range []string{"ap", "a", ""} {
					tt.Key(0, ui.KeyBackspace)
					tt.Frame()
					if ctrl.filterText != want || !tt.Focused(m.FilterPlaceholder) {
						t.Fatalf("after Backspace: filterText=%q focused=%v, want %q/true",
							ctrl.filterText, tt.Focused(m.FilterPlaceholder), want)
					}
				}
				for _, step := range []struct {
					ch   string
					want string
				}{
					{"x", "x"},
					{"y", "xy"},
				} {
					tt.Type(step.ch)
					tt.Frame()
					if ctrl.filterText != step.want || !tt.Focused(m.FilterPlaceholder) {
						t.Fatalf("after clear + Type(%q): filterText=%q focused=%v, want %q/true",
							step.ch, ctrl.filterText, tt.Focused(m.FilterPlaceholder), step.want)
					}
				}

				// Crossing the 600-DIP stacking threshold while focused must preserve focus too.
				nextW := 1440
				if startW < 840 {
					// Keep the narrow page parent. At 760 the search bar
					// has 732 DIP and places the count back on the first row.
					nextW = 760
				} else if startW >= 1000 {
					nextW = 840
				}
				tt.SetSize(nextW, 600)
				tt.Frame()
				tt.Type("z")
				tt.Frame()
				if ctrl.filterText != "xyz" || !tt.Focused(m.FilterPlaceholder) {
					t.Fatalf("after resize to %d + Type(z): filterText=%q focused=%v, want xyz/true",
						nextW, ctrl.filterText, tt.Focused(m.FilterPlaceholder))
				}

				// Programmatic clear (hasMeta true -> false) also keeps focus for the next input.
				w.do(func() { ctrl.filterText = "" })
				tt.Frame()
				tt.Type("k")
				tt.Frame()
				if ctrl.filterText != "k" || !tt.Focused(m.FilterPlaceholder) {
					t.Fatalf("after programmatic clear + Type(k): filterText=%q focused=%v, want k/true",
						ctrl.filterText, tt.Focused(m.FilterPlaceholder))
				}
			})
		}
	}
}
