package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

// TestGR63CompactRecordRowUsesOneKeyedRoot renders real capture rows in
// isolation. The old implementation built two keyed Columns per row (one
// unused), which a Tester rejects as one key under one parent; the step
// between rows also proves the compact height stays fixed while the
// comfortable row keeps its taller, content-driven layout.
func TestGR63CompactRecordRowUsesOneKeyedRoot(t *testing.T) {
	a, _, _ := openGR53CaptureTestProject(t, "GR63 Row Root")
	m := a.gr53CaptureMsg()
	ctrl := a.gr53Capture(false)
	records := gr62cTestRecords()

	render := func(t *testing.T, density int) (ui.Rect, ui.Rect) {
		t.Helper()
		ctrl.density = density
		var first, second ui.Rect
		tt := ui.NewTester(func(c *ui.Context) {
			p := uikit.PaletteFor(c.Theme())
			ui.Column(c).FillWidth().Gap(gr62cRecordRowGap).Children(func() {
				a.gr59RenderCaptureRecordRow(c, p, m, ctrl, 0, records[0], false, false)
				a.gr59RenderCaptureRecordRow(c, p, m, ctrl, 1, records[1], false, false)
			})
		}, 680, 240)
		tt.Frame()
		var ok1, ok2 bool
		first, ok1 = tt.Find("GET /search")
		second, ok2 = tt.Find("GET /error")
		if !ok1 || !ok2 || first.W <= 0 || second.W <= 0 {
			t.Fatalf("density %d rows not found: first=%+v ok=%v second=%+v ok=%v",
				density, first, ok1, second, ok2)
		}
		return first, second
	}

	first, second := render(t, 0)
	if step, want := second.Y-first.Y, gr62cCompactRowHeight+gr62cRecordRowGap; step < want-0.5 || step > want+0.5 {
		t.Fatalf("compact row step = %g DIP, want %g", step, want)
	}

	comfortFirst, comfortSecond := render(t, 1)
	if step := comfortSecond.Y - comfortFirst.Y; step <= gr62cCompactRowHeight+gr62cRecordRowGap {
		t.Fatalf("comfortable row step = %g DIP, want more than the compact %g",
			step, gr62cCompactRowHeight+gr62cRecordRowGap)
	}
}

// TestGR63DensitySwitchBilingualWidth builds the real switch alone so its
// track geometry is measurable. Both language pairs need equal segments wide
// enough for the longer label plus padding; the old intrinsic track was only
// as wide as the two labels and squeezed "Comfortable".
func TestGR63DensitySwitchBilingualWidth(t *testing.T) {
	for _, tc := range []struct {
		lang     language
		minWidth float32
	}{
		{langEnglish, 200},
		{langSimplifiedChinese, 124},
	} {
		tc := tc
		t.Run(string(tc.lang), func(t *testing.T) {
			a, _, _ := openGR53CaptureTestProject(t, "GR63 Density "+string(tc.lang))
			a.mgr.cfg.cfg.Language = string(tc.lang)
			m2 := a.gr62cMsg()
			ctrl := a.gr53Capture(false)
			var track ui.Rect
			tt := ui.NewTester(func(c *ui.Context) {
				p := uikit.PaletteFor(c.Theme())
				track = a.gr63DensitySwitchElement(c, p, ctrl).Bounds()
			}, 640, 120)
			tt.Frame()
			tt.Frame()
			if track.W < tc.minWidth-0.5 {
				t.Fatalf("density switch width = %g DIP, want at least %g", track.W, tc.minWidth)
			}
			if track.H < 23.5 {
				t.Fatalf("density switch height = %g DIP, want the 24 DIP track", track.H)
			}
			for _, label := range []string{m2.DensityCompact, m2.DensityComfortable} {
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("density label %q not laid out: %+v ok=%v", label, r, ok)
				}
				if r.X < track.X-0.5 || r.X+r.W > track.X+track.W+0.5 {
					t.Fatalf("density label %q leaves the track: label=%+v track=%+v", label, r, track)
				}
			}

			// The wider track must keep the real segment hit areas working.
			if err := tt.Click(m2.DensityComfortable); err != nil {
				t.Fatalf("click comfortable: %v", err)
			}
			tt.Frame()
			if ctrl.density != 1 {
				t.Fatalf("density after comfortable click = %d, want 1", ctrl.density)
			}
			if err := tt.Click(m2.DensityCompact); err != nil {
				t.Fatalf("click compact: %v", err)
			}
			tt.Frame()
			if ctrl.density != 0 {
				t.Fatalf("density after compact click = %d, want 0", ctrl.density)
			}
		})
	}
}

// TestGR63CaptureResultsTitleAcrossWidths checks the real capture page at the
// narrow and wide boundaries with long counts. The counts must never squeeze
// the title or the density switch: when one row cannot hold everything they
// move to a right-aligned row of their own.
func TestGR63CaptureResultsTitleAcrossWidths(t *testing.T) {
	for _, tc := range []struct {
		name        string
		lang        language
		w, h        int
		countsBelow bool
	}{
		{"en/460", langEnglish, 460, 680, true},
		{"en/540", langEnglish, 540, 680, true},
		{"en/840", langEnglish, 840, 720, true},
		{"en/1024", langEnglish, 1024, 720, false},
		{"en/1320", langEnglish, 1320, 860, false},
		{"zh/460", langSimplifiedChinese, 460, 680, false},
		{"zh/540", langSimplifiedChinese, 540, 680, false},
		{"zh/840", langSimplifiedChinese, 840, 720, false},
		{"zh/1024", langSimplifiedChinese, 1024, 720, false},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "GR63 Title "+tc.name)
			a.mgr.cfg.cfg.Language = string(tc.lang)
			m := a.gr53CaptureMsg()
			m2 := a.gr62cMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			w.do(func() {
				ctrl.snapshot = capture.Snapshot{
					State:   capture.Running,
					Active:  123,
					Records: make([]capture.Record, 1000),
				}
				// Keep the record rows out of the frame while the totals stay
				// long: the search result count is deliberately zero.
				ctrl.filterText = "no-such-record"
			})
			tt := ui.NewTester(w.view(a), tc.w, tc.h)
			tt.Frame()
			tt.Frame()

			title, ok := tt.Find(m.ResultsTitle)
			if !ok {
				t.Fatalf("results title missing; texts=%v", tt.Texts())
			}
			compact, ok := tt.Find(m2.DensityCompact)
			if !ok {
				t.Fatalf("compact label missing; texts=%v", tt.Texts())
			}
			comfortable, ok := tt.Find(m2.DensityComfortable)
			if !ok {
				t.Fatalf("comfortable label missing; texts=%v", tt.Texts())
			}
			active, ok := tt.Find(fmt.Sprintf(m.ActiveFlowsFmt, 123))
			if !ok {
				t.Fatalf("active-flow count missing; texts=%v", tt.Texts())
			}
			records, ok := tt.Find(fmt.Sprintf(m.RecordsSummaryFmt, 1000, capture.MaxRecords))
			if !ok {
				t.Fatalf("records summary missing; texts=%v", tt.Texts())
			}
			for name, r := range map[string]ui.Rect{
				"title": title, "compact": compact, "comfortable": comfortable,
				"active count": active, "records summary": records,
			} {
				if r.W <= 0 || r.H <= 0 || r.X < -0.5 || r.Y < -0.5 ||
					r.X+r.W > float32(tc.w)+0.5 || r.Y+r.H > float32(tc.h)+0.5 {
					t.Fatalf("%s outside the %dx%d window: %+v", name, tc.w, tc.h, r)
				}
			}
			if compact.X+compact.W > comfortable.X+0.5 {
				t.Fatalf("density segments overlap: compact=%+v comfortable=%+v", compact, comfortable)
			}

			sameRow := active.Y < title.Y+title.H-0.5 && active.Y+active.H > title.Y+0.5
			if sameRow == tc.countsBelow {
				t.Fatalf("counts below title row = %v, want %v (title=%+v active=%+v)",
					!sameRow, tc.countsBelow, title, active)
			}
			if tc.countsBelow {
				if active.Y < title.Y+title.H-0.5 {
					t.Fatalf("counts not fully below the title row: title=%+v active=%+v", title, active)
				}
			} else {
				switchRight := maxf(compact.X+compact.W, comfortable.X+comfortable.W)
				if switchRight+gr63ResultsTitleGap-0.5 > active.X {
					t.Fatalf("counts squeeze the density switch: switch right=%g counts=%+v",
						switchRight, active)
				}
			}
		})
	}
}

func maxf(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

// TestGR63SettingsRailSpacing shows the category rail keeps its 30 DIP rows
// with a visible gap and that the last category stays reachable at the
// default project window size.
func TestGR63SettingsRailSpacing(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		lang := lang
		t.Run(string(lang), func(t *testing.T) {
			const winW, winH = 1200, 820
			tt, cfg, _ := settingsSheetFixture(t, lang, winW, winH)
			tt.Frame()
			titles := settingsCategoryTitles(cfg.language())
			rects := make([]ui.Rect, len(titles))
			for i, title := range titles {
				r, ok := tt.Find(title)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("settings category %q not laid out: %+v ok=%v", title, r, ok)
				}
				rects[i] = r
			}
			for i := 1; i < len(rects); i++ {
				pitch := rects[i].Y - rects[i-1].Y
				if pitch < 33.5 || pitch > 35.5 {
					t.Fatalf("category pitch %q->%q = %g DIP, want 34 (30 row + 4 gap)",
						titles[i-1], titles[i], pitch)
				}
			}
			last := rects[len(rects)-1]
			if last.Y+last.H > float32(winH)+0.5 {
				t.Fatalf("last category %q outside the window: %+v", titles[len(titles)-1], last)
			}
		})
	}
}

// TestGR63ImportPolicyDropdown exercises the localized policy drop-down at the
// 1024×660 dialog size: only the chosen policy shows before it opens, every
// option fits once open, index mapping drives the staged plan, and an unknown
// stored index displays the conservative fail policy instead of overwrite.
func TestGR63ImportPolicyDropdown(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		lang := lang
		t.Run(string(lang), func(t *testing.T) {
			a, _ := openTestProject(t, "GR63 Policy "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			im := a.interopMsg()
			pmFile := filepath.Join(t.TempDir(), "orders.postman_collection.json")
			pmContent := `{
  "info": {
    "name": "Orders API",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "item": [
    {
      "name": "List Orders",
      "request": {"method": "GET", "url": "https://api.example.com/orders"}
    }
  ]
}`
			if err := os.WriteFile(pmFile, []byte(pmContent), 0o644); err != nil {
				t.Fatalf("write postman fixture: %v", err)
			}
			a.OpenImportFileModal(pmFile)
			st := a.Interop()
			tt := ui.NewTester(a.InteropView, 1024, 660)
			tt.Frame()

			if err := tt.Click(im.ConfirmApplyButton); err != nil {
				t.Fatalf("apply first import: %v", err)
			}
			tt.Frame()
			if err := tt.Click(im.PreviewButton); err != nil {
				t.Fatalf("preview duplicate import: %v", err)
			}
			tt.Frame()
			if !tt.HasText("[BLOCKED]") {
				t.Fatalf("duplicate import under the fail policy is not blocked; texts=%v", tt.Texts())
			}

			// Before opening, only the chosen policy is visible: the four
			// localized labels no longer share one cramped row.
			if !tt.HasText(im.PolicyFail) {
				t.Fatalf("policy trigger does not show the fail policy; texts=%v", tt.Texts())
			}
			for _, hidden := range []string{im.PolicyRename, im.PolicyOverwrite, im.PolicySkip} {
				if tt.HasText(hidden) {
					t.Fatalf("policy %q visible while its drop-down is closed; texts=%v", hidden, tt.Texts())
				}
			}
			if err := tt.Click(im.PolicyFail); err != nil {
				t.Fatalf("open policy drop-down: %v", err)
			}
			tt.Frame()
			for _, label := range []string{im.PolicyFail, im.PolicyRename, im.PolicyOverwrite, im.PolicySkip} {
				if !tt.HasText(label) {
					t.Fatalf("policy option %q missing from the open drop-down; texts=%v", label, tt.Texts())
				}
			}

			// Copy with New ID re-stages the existing plan once, turning the
			// blocked preview into an applyable one.
			if err := tt.Click(im.PolicyRename); err != nil {
				t.Fatalf("choose copy policy: %v", err)
			}
			tt.Advance(time.Second)
			tt.Frame()
			if st.ConflictPolicyIdx != 1 {
				t.Fatalf("policy index after copy = %d, want 1", st.ConflictPolicyIdx)
			}
			if !tt.HasText("[READY TO APPLY]") {
				t.Fatalf("copy policy did not restage the plan; texts=%v", tt.Texts())
			}

			// Overwrite and skip keep their own indices.
			if err := tt.Click(im.PolicyRename); err != nil {
				t.Fatalf("reopen policy drop-down: %v", err)
			}
			tt.Frame()
			if err := tt.Click(im.PolicyOverwrite); err != nil {
				t.Fatalf("choose overwrite policy: %v", err)
			}
			tt.Advance(time.Second)
			tt.Frame()
			if st.ConflictPolicyIdx != 2 {
				t.Fatalf("policy index after overwrite = %d, want 2", st.ConflictPolicyIdx)
			}
			if err := tt.Click(im.PolicyOverwrite); err != nil {
				t.Fatalf("reopen policy drop-down: %v", err)
			}
			tt.Frame()
			if err := tt.Click(im.PolicySkip); err != nil {
				t.Fatalf("choose skip policy: %v", err)
			}
			tt.Advance(time.Second)
			tt.Frame()
			if st.ConflictPolicyIdx != 3 {
				t.Fatalf("policy index after skip = %d, want 3", st.ConflictPolicyIdx)
			}

			// An out-of-range stored value shows the fail policy; it is not
			// silently presented as overwrite.
			st.ConflictPolicyIdx = 99
			tt.Advance(time.Second)
			tt.Frame()
			if !tt.HasText(im.PolicyFail) || tt.HasText(im.PolicyOverwrite) {
				t.Fatalf("unknown policy index did not display fail: texts=%v", tt.Texts())
			}
			if st.ConflictPolicyIdx != 99 {
				t.Fatalf("unknown policy index was rewritten without a choice: %d", st.ConflictPolicyIdx)
			}
			if err := tt.Click(im.PolicyFail); err != nil {
				t.Fatalf("open policy drop-down after unknown index: %v", err)
			}
			tt.Frame()
			if err := tt.Click(im.PolicyRename); err != nil {
				t.Fatalf("recover with copy policy: %v", err)
			}
			tt.Advance(time.Second)
			tt.Frame()
			if st.ConflictPolicyIdx != 1 {
				t.Fatalf("policy index after recovering from unknown = %d, want 1", st.ConflictPolicyIdx)
			}
		})
	}
}

// TestGR63ImportSourceSelectorBilingual verifies the three source labels are
// either fully shown by the shared segmented control or moved into an equally
// indexed drop-down, and that switching sources still resets the policy and
// the staged plan.
func TestGR63ImportSourceSelectorBilingual(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		lang := lang
		t.Run(string(lang), func(t *testing.T) {
			a, _ := openTestProject(t, "GR63 Source "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			im := a.interopMsg()
			labels := []string{im.SourceCURL, im.SourcePostman, im.SourcePortableBundle}
			a.OpenImportModal(ImportSourcePostman)
			st := a.Interop()
			st.StagedPlan = nil
			var segmented bool
			tt := ui.NewTester(func(c *ui.Context) {
				segmented = gr63ImportSourceSegmentedFits(c, labels)
				a.InteropView(c)
			}, 1024, 660)
			tt.Frame()

			if segmented {
				for _, label := range labels {
					if _, ok := tt.Find(label); !ok {
						t.Fatalf("segmented source label %q missing; texts=%v", label, tt.Texts())
					}
				}
			} else {
				if _, ok := tt.Find(im.SourcePortableBundle); ok {
					t.Fatalf("drop-down source shows every option while closed; texts=%v", tt.Texts())
				}
			}

			chooseSource := func(current, next string, want int) {
				t.Helper()
				if _, ok := tt.Find(next); !ok {
					if err := tt.Click(current); err != nil {
						t.Fatalf("open source drop-down via %q: %v", current, err)
					}
					tt.Frame()
				}
				if err := tt.Click(next); err != nil {
					t.Fatalf("choose source %q: %v", next, err)
				}
				tt.Advance(time.Second)
				tt.Frame()
				if st.ImportSourceKind != want {
					t.Fatalf("source after choosing %q = %d, want %d", next, st.ImportSourceKind, want)
				}
				if wantPolicy := defaultConflictPolicyIdx(want); st.ConflictPolicyIdx != wantPolicy {
					t.Fatalf("policy after source %q = %d, want %d", next, st.ConflictPolicyIdx, wantPolicy)
				}
				if st.StagedPlan != nil {
					t.Fatalf("source %q kept a staged plan", next)
				}
			}
			chooseSource(im.SourcePostman, im.SourcePortableBundle, ImportSourcePortable)
			chooseSource(im.SourcePortableBundle, im.SourceCURL, ImportSourceCURL)
			chooseSource(im.SourceCURL, im.SourcePostman, ImportSourcePostman)
		})
	}
}
