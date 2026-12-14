package desktop

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
)

// GR61 detail regressions: copy icons beside values and section titles, the
// shared tab/row motion, and the narrow and duplicate-field cases. The SPEC for
// this round allows building only, so these tests are compiled but not run:
// pixel, geometry and animation assertions stay explicitly unverified.

func TestGR61InspectCopyIconGeometryAndClipboard(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR61 Copy Icons")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	// A long refresh interval keeps the wall-clock poller from publishing
	// snapshots mid-test: the stub's data is read directly for inspection.
	stub := gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = time.Hour })
	var copied string
	ctrl.writeClipboardFn = func(_ *ui.Context, text string) bool {
		copied = text
		return true
	}

	tt := ui.NewTester(w.view(a), 1240, 900)
	tt.Frame()
	if err := tt.Click("api.example.com:80"); err != nil {
		t.Fatalf("select flow: %v", err)
	}
	tt.Frame()

	// The field copy icon hugs the value's real width (4–8 DIP) and keeps a
	// 24–28 DIP hit target instead of a row of identical text buttons.
	value, okValue := tt.Find("10.0.0.2:52000")
	icon, okIcon := tt.Find(m.InspectCopyValue + " Src")
	if !okValue || !okIcon {
		t.Fatalf("missing Src value (%v) or its copy icon (%v): %v", okValue, okIcon, tt.Texts())
	}
	if gap := icon.X - (value.X + value.W); gap < 4 || gap > 8 {
		t.Fatalf("Src copy icon gap = %.1f DIP; want 4–8", gap)
	}
	if icon.W < 24 || icon.W > 28 {
		t.Fatalf("copy hit target width = %.1f DIP; want 24–28", icon.W)
	}
	if err := tt.Click(m.InspectCopyValue + " Src"); err != nil {
		t.Fatalf("copy Src: %v", err)
	}
	if copied != "10.0.0.2:52000" {
		t.Fatalf("copied Src = %q", copied)
	}

	// Record and target copies stay separate actions beside their own lines.
	if _, ok := tt.Find(m.InspectCopyRecord); !ok {
		t.Fatal("record copy icon missing")
	}
	sub := gr59RecordBadgeText(m, ctrl.selFlow) + " · " + ctrl.selFlow.Target
	subRect, okSub := tt.Find(sub)
	targetIcon, okTargetIcon := tt.Find(m.InspectCopyTarget)
	if !okSub || !okTargetIcon {
		t.Fatalf("missing target line (%v) or its copy icon (%v): %v", okSub, okTargetIcon, tt.Texts())
	}
	// The target icon hugs the target itself; a geo attribution follows the
	// icon instead of pushing it to the row's right edge.
	if gap := targetIcon.X - (subRect.X + subRect.W); gap < 4 || gap > 8 {
		t.Fatalf("target copy icon gap = %.1f DIP; want 4–8", gap)
	}

	// Duplicate header names keep their order, and each row's icon copies that
	// occurrence's raw value: the second click uses the same geometry the
	// layout gives every header row (8 DIP gap + half the 26 DIP icon).
	dup := &capture.HTTPExchange{
		FlowID: 7, Scheme: "http", Method: "GET", Host: "api.example.com",
		Path: "/v1/items", URL: "http://api.example.com/v1/items", Proto: "HTTP/1.1",
		RequestHeaders: []capture.HTTPHeader{
			{Name: "X-Dup", Value: "first"},
			{Name: "X-Dup", Value: "second"},
		},
		StatusCode: 200, StatusText: "OK",
		ResponseHeaders: []capture.HTTPHeader{{Name: "Content-Type", Value: "text/plain"}},
		ResponseBody:    []byte("ok"),
	}
	stub.setInspectData([]capture.PacketRecord{gr60TestPacket(7)}, map[uint64]*capture.HTTPExchange{7: dup})
	w.do(func() { ctrl.packetTab = 2 })
	tt.Frame()
	first, okFirst := tt.Find("X-Dup: first")
	second, okSecond := tt.Find("X-Dup: second")
	if !okFirst || !okSecond {
		t.Fatalf("duplicate headers not rendered in order: first=%v second=%v %v",
			okFirst, okSecond, tt.Texts())
	}
	if _, ok := tt.Find(m.InspectCopyValue + " X-Dup"); !ok {
		t.Fatal("duplicate header copy icon has no accessible name")
	}
	// The request/response titles keep their copy icons beside the title, not
	// at the far edge of a grown text row.
	reqTitle, okReqTitle := tt.Find(m.InspectHTTPTitle)
	reqIcon, okReqIcon := tt.Find(m.InspectCopyRequest)
	if !okReqTitle || !okReqIcon {
		t.Fatalf("missing request title or copy icon: title=%v icon=%v", okReqTitle, okReqIcon)
	}
	if gap := reqIcon.X - (reqTitle.X + reqTitle.W); gap < 4 || gap > 8 {
		t.Fatalf("request copy icon gap = %.1f DIP; want 4–8", gap)
	}
	respTitle, okRespTitle := tt.Find(m.InspectResponseStatus)
	respIcon, okRespIcon := tt.Find(m.InspectCopyResponse)
	if !okRespTitle || !okRespIcon {
		t.Fatalf("missing response title or copy icon: title=%v icon=%v", okRespTitle, okRespIcon)
	}
	if gap := respIcon.X - (respTitle.X + respTitle.W); gap < 4 || gap > 8 {
		t.Fatalf("response copy icon gap = %.1f DIP; want 4–8", gap)
	}
	const headerGap, iconHalf = float32(8), float32(13)
	tt.ClickAt(first.X+first.W+headerGap+iconHalf, first.Y+first.H/2)
	if copied != "first" {
		t.Fatalf("first duplicate header copy = %q", copied)
	}
	tt.ClickAt(second.X+second.W+headerGap+iconHalf, second.Y+second.H/2)
	if copied != "second" {
		t.Fatalf("second duplicate header copy = %q", copied)
	}
}

func TestGR61InspectCopyIconsNarrowWindow(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR61 Copy Icons Narrow")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = time.Hour })
	var copied string
	ctrl.writeClipboardFn = func(_ *ui.Context, text string) bool {
		copied = text
		return true
	}
	tt := ui.NewTester(w.view(a), 640, 900)
	tt.Frame()
	if err := tt.Click("api.example.com:80"); err != nil {
		t.Fatalf("select flow in narrow layout: %v", err)
	}
	tt.Frame()
	// The compact layout must still build the same copy actions; the detail
	// panel itself scrolls as a whole, so the actions live with their values.
	for _, label := range []string{m.InspectCopyRecord, m.InspectCopyTarget, m.InspectCopyValue + " Src"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("narrow layout missing copy action %q; texts=%v", label, tt.Texts())
		}
	}
	if err := tt.Click(m.InspectCopyValue + " Src"); err != nil {
		t.Fatalf("copy Src in narrow layout: %v", err)
	}
	if copied != "10.0.0.2:52000" {
		t.Fatalf("narrow copied Src = %q", copied)
	}
}

func TestGR61InspectTabTransitionAndReduceMotion(t *testing.T) {
	for _, reduce := range []bool{false, true} {
		t.Run(fmt.Sprint("reduce=", reduce), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, fmt.Sprint("GR61 Tabs ", reduce))
			m := a.gr53CaptureMsg()
			a.GR53OpenCapture()
			gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = time.Hour })
			tt := ui.NewTester(w.view(a), 1240, 900)
			tt.SetPreferences(ui.Preferences{ReduceMotion: reduce})
			tt.Frame()
			if err := tt.Click("api.example.com:80"); err != nil {
				t.Fatalf("select flow: %v", err)
			}
			tt.Frame()
			if err := tt.Click(m.InspectTabHex); err != nil {
				t.Fatalf("open Hex tab: %v", err)
			}
			tt.Advance(40 * time.Millisecond)
			tt.Frame()
			if !tt.HasText("48 54 54 50") {
				t.Fatalf("hex page missing mid-transition: %v", tt.Texts())
			}
			// Only the selected page exists: switching never stacks pages.
			if tt.HasText("10.0.0.2:52000") {
				t.Fatal("overview page stayed built beside the hex page")
			}
			if !reduce && !tt.FramePending() {
				t.Fatal("tab content did not animate without reduced motion")
			}
			if reduce && tt.FramePending() {
				t.Fatal("reduced motion still animates the tab content")
			}
			tt.Advance(2 * time.Second)
			tt.Frame()
			if tt.FramePending() {
				t.Fatal("tab content keeps repainting after it settles")
			}
		})
	}
}

func TestGR61InspectHexModeTransition(t *testing.T) {
	for _, reduce := range []bool{false, true} {
		t.Run(fmt.Sprint("reduce=", reduce), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, fmt.Sprint("GR61 Hex ", reduce))
			m := a.gr53CaptureMsg()
			a.GR53OpenCapture()
			gr60StartStubSession(t, a, w, func(c *gr53CaptureController) { c.refreshInterval = time.Hour })
			tt := ui.NewTester(w.view(a), 1240, 900)
			tt.SetPreferences(ui.Preferences{ReduceMotion: reduce})
			tt.Frame()
			if err := tt.Click("api.example.com:80"); err != nil {
				t.Fatalf("select flow: %v", err)
			}
			tt.Frame()
			if err := tt.Click(m.InspectTabHex); err != nil {
				t.Fatalf("open Hex tab: %v", err)
			}
			tt.Advance(time.Second)
			tt.Frame()
			if !tt.HasText("48 54 54 50") {
				t.Fatalf("raw hex missing after settling: %v", tt.Texts())
			}

			// The secondary Raw/Payload/Text switch uses the shared TabContent
			// transition and builds only the chosen dump.
			if err := tt.Click(m.InspectHexText); err != nil {
				t.Fatalf("switch to payload text: %v", err)
			}
			tt.Advance(40 * time.Millisecond)
			tt.Frame()
			if !tt.HasText("HTTP/1.1 200 OK") {
				t.Fatalf("payload text mode missing mid-transition: %v", tt.Texts())
			}
			if tt.HasText("48 54 54 50") {
				t.Fatal("raw hex dump stayed built beside the payload text mode")
			}
			if !reduce && !tt.FramePending() {
				t.Fatal("hex mode switch did not animate without reduced motion")
			}
			if reduce && tt.FramePending() {
				t.Fatal("reduced motion still animates the hex mode switch")
			}

			// Rapid switching retargets the same transition and settles on the
			// last mode with exactly one dump built.
			for _, label := range []string{m.InspectHexRaw, m.InspectHexText, m.InspectHexPayload, m.InspectHexText} {
				if err := tt.Click(label); err != nil {
					t.Fatalf("rapid hex switch %q: %v", label, err)
				}
			}
			tt.Frame()
			if !tt.HasText("HTTP/1.1 200 OK") || tt.HasText("48 54 54 50") {
				t.Fatalf("rapid hex switching stacked or lost pages: %v", tt.Texts())
			}
			tt.Advance(2 * time.Second)
			tt.Frame()
			if tt.FramePending() {
				t.Fatal("hex mode keeps repainting after it settles")
			}
		})
	}
}

func TestGR61StaggerOrderIsBounded(t *testing.T) {
	if got := gr61StaggerOrder(-1); got != 0 {
		t.Fatalf("negative order = %d", got)
	}
	if got := gr61StaggerOrder(3); got != 3 {
		t.Fatalf("in-range order = %d", got)
	}
	if got := gr61StaggerOrder(999); got != gr61InspectStaggerMax {
		t.Fatalf("capped order = %d; want %d", got, gr61InspectStaggerMax)
	}
}
