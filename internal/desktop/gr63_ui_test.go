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
	// The project fixture opens a project, not the capture page, so the
	// controller the row renderer reads is built here instead of requested
	// from a page that never opened it.
	a, _ := openTestProject(t, "GR63 Row Root")
	m := a.gr53CaptureMsg()
	ctrl := newGR53CaptureController()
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
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		lang := lang
		t.Run(string(lang), func(t *testing.T) {
			a, _ := openTestProject(t, "GR63 Density "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m2 := a.gr62cMsg()
			ctrl := newGR53CaptureController()

			var track ui.Rect
			var longest float32
			tt := ui.NewTester(func(c *ui.Context) {
				measure := func(label string) float32 {
					w, _ := c.MeasureText(0, ui.Span{Text: label, Size: 13, Weight: 600})
					return w
				}
				longest = maxf(measure(m2.DensityCompact), measure(m2.DensityComfortable))
				track = a.gr63DensitySwitchElement(c, uikit.PaletteFor(c.Theme()), ctrl).Bounds()
			}, 640, 120)
			tt.Frame()
			tt.Frame()
			if track.H < 23.5 {
				t.Fatalf("density switch height = %g DIP, want the 24 DIP track", track.H)
			}
			// Every cell is as wide as the longer label plus both paddings,
			// bound below by the minimum cell, so the track cannot clip it.
			cell := longest + 2*gr63DensityLabelPad
			if cell < gr63DensityMinCell {
				cell = gr63DensityMinCell
			}
			if want := 2*cell + 2*gr63DensityTrackInset; track.W < want-0.5 {
				t.Fatalf("density switch width = %g DIP, want at least %g for the longer label", track.W, want)
			}
			cells := make([]ui.Rect, 0, 2)
			for _, label := range []string{m2.DensityCompact, m2.DensityComfortable} {
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("density label %q not laid out: %+v ok=%v", label, r, ok)
				}
				if r.X < track.X-0.5 || r.X+r.W > track.X+track.W+0.5 {
					t.Fatalf("density label %q leaves the track: label=%+v track=%+v", label, r, track)
				}
				cells = append(cells, r)
			}
			// The two segments are equal-width cells that must not overlap:
			// sharing one width is what keeps the pair visually separate.
			if d := cells[0].W - cells[1].W; d > 0.5 || d < -0.5 {
				t.Fatalf("density cells differ in width: %+v vs %+v", cells[0], cells[1])
			}
			if cells[0].X+cells[0].W > cells[1].X+0.5 {
				t.Fatalf("density cells overlap: %+v vs %+v", cells[0], cells[1])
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
// move to a right-aligned row of their own, and every control keeps its
// natural width.
func TestGR63CaptureResultsTitleAcrossWidths(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang language
		w, h int
		// counts pins where the two counts must sit: "below" when the row is
		// certainly too narrow for them, "same" when it certainly fits, and ""
		// when the boundary is close enough that only the no-squeeze
		// invariants are checked.
		counts string
	}{
		{"en/460", langEnglish, 460, 680, "below"},
		{"en/540", langEnglish, 540, 680, ""},
		{"en/840", langEnglish, 840, 720, ""},
		{"en/1024", langEnglish, 1024, 720, "same"},
		{"en/1320", langEnglish, 1320, 860, "same"},
		{"zh/460", langSimplifiedChinese, 460, 680, "same"},
		{"zh/540", langSimplifiedChinese, 540, 680, "same"},
		{"zh/840", langSimplifiedChinese, 840, 720, "same"},
		{"zh/1024", langSimplifiedChinese, 1024, 720, "same"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "GR63 Title "+tc.name)
			a.mgr.cfg.cfg.Language = string(tc.lang)
			m := a.gr53CaptureMsg()
			m2 := a.gr62cMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			if ctrl == nil {
				t.Fatal("capture controller was not created by opening the page")
			}
			w.do(func() {
				ctrl.snapshot = capture.Snapshot{
					State:   capture.Running,
					Active:  123,
					Records: make([]capture.Record, 1000),
				}
				// No record matches, so only the totals stay long.
				ctrl.filterText = "no-such-record"
			})

			var activeW, recordsW, densityLabelW float32
			view := w.view(a)
			tt := ui.NewTester(func(c *ui.Context) {
				measure := func(text string, size float32, weight int) float32 {
					v, _ := c.MeasureText(0, ui.Span{Text: text, Size: size, Weight: weight})
					return v
				}
				activeW = measure(fmt.Sprintf(m.ActiveFlowsFmt, 123), 11, 0)
				recordsW = measure(fmt.Sprintf(m.RecordsSummaryFmt, 1000, capture.MaxRecords), 11, 0)
				densityLabelW = maxf(measure(m2.DensityCompact, 13, 600), measure(m2.DensityComfortable, 13, 600))
				view(c)
			}, tc.w, tc.h)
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
			// The switch cells are what the row gives the labels; a squeezed
			// cell is exactly the reported clipping.
			if compact.W < densityLabelW+2*gr63DensityLabelPad-1 {
				t.Fatalf("compact cell %g DIP cannot hold its label (%g + padding)", compact.W, densityLabelW)
			}
			if comfortable.W < densityLabelW+2*gr63DensityLabelPad-1 {
				t.Fatalf("comfortable cell %g DIP cannot hold its label (%g + padding)", comfortable.W, densityLabelW)
			}
			// Both counts keep their natural width: squeezing them is the
			// other half of the reported bug.
			if active.W+1 < activeW {
				t.Fatalf("active-flow count squeezed: %g < %g", active.W, activeW)
			}
			if records.W+1 < recordsW {
				t.Fatalf("records summary squeezed: %g < %g", records.W, recordsW)
			}

			overlapY := func(x, y ui.Rect) bool {
				return x.Y < y.Y+y.H-0.5 && x.Y+x.H > y.Y+0.5
			}
			sameRow := overlapY(active, title)
			switch tc.counts {
			case "below":
				if sameRow {
					t.Fatalf("counts share the title row at %dx%d; title=%+v counts=%+v", tc.w, tc.h, title, active)
				}
			case "same":
				if !sameRow {
					t.Fatalf("counts left the title row at %dx%d; title=%+v counts=%+v", tc.w, tc.h, title, active)
				}
			}
			if sameRow {
				switchRight := maxf(compact.X+compact.W, comfortable.X+comfortable.W)
				if switchRight+gr63ResultsTitleGap-0.5 > active.X {
					t.Fatalf("counts squeeze the density switch: switch right=%g counts=%+v", switchRight, active)
				}
				if !overlapY(active, records) {
					t.Fatalf("counts split across rows: active=%+v records=%+v", active, records)
				}
			} else {
				if active.Y < title.Y+title.H-0.5 || active.Y < comfortable.Y+comfortable.H-0.5 {
					t.Fatalf("counts not below the title row: title=%+v switch=%+v counts=%+v", title, comfortable, active)
				}
				if !overlapY(active, records) {
					t.Fatalf("counts split across rows: active=%+v records=%+v", active, records)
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

// TestGR63ImportPolicyDropdown exercises the localized policy drop-down in a
// 1024-wide window with the same Postman fixture the existing import test
// uses. The modal itself is a fixed 780 DIP wide, so the strategy column keeps
// the reported 1024x660 geometry while an 860-DIP-tall window leaves the footer
// reachable. Only the chosen policy shows before it opens, every option fits
// once open, index mapping drives the staged plan, and an unknown stored index
// displays the conservative fail policy instead of overwrite. The badges are
// read from the language's own messages: the renderer wraps them in brackets
// and never shows the English text in Chinese.
func TestGR63ImportPolicyDropdown(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		lang := lang
		t.Run(string(lang), func(t *testing.T) {
			a, ps := openTestProject(t, "GR63 Policy "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			_ = a.InitFileSync()
			im := a.interopMsg()
			blocked := "[" + im.BlockedBadge + "]"
			applyable := "[" + im.CanApplyBadge + "]"

			pmFile := filepath.Join(t.TempDir(), "orders.postman_collection.json")
			pmContent := `{
  "info": {
    "name": "Orders API",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "item": [
    {
      "name": "List Orders",
      "event": [
        {"listen": "test", "script": {"exec": ["pm.test('ok', function(){});"]}}
      ],
      "request": {
        "method": "GET",
        "url": "https://api.example.com/orders"
      }
    }
  ]
}`
			if err := os.WriteFile(pmFile, []byte(pmContent), 0o644); err != nil {
				t.Fatalf("write postman fixture: %v", err)
			}
			a.OpenImportFileModal(pmFile)
			st := a.Interop()
			// Width 1024 keeps the reported dialog width; the modal itself is
			// a fixed 780 DIP wide, so the strategy column is the same size as
			// in the 1024x660 dialog while the footer stays inside the window.
			tt := ui.NewTester(a.InteropView, 1024, 860)
			tt.Frame()
			if !tt.HasText(applyable) {
				t.Fatalf("initial Postman preview is not applyable; texts=%v", tt.Texts())
			}
			if err := tt.Click(im.ConfirmApplyButton); err != nil {
				t.Fatalf("apply first import: %v", err)
			}
			tt.Frame()
			if _, ok := ps.project.Requests["req-list-orders"]; !ok {
				t.Fatalf("first import did not create req-list-orders; have %v", ps.project.Order)
			}

			// The same file again under the default fail policy is blocked.
			if err := tt.Click(im.PreviewButton); err != nil {
				t.Fatalf("preview duplicate import: %v", err)
			}
			tt.Frame()
			if !tt.HasText(blocked) {
				t.Fatalf("duplicate import under the fail policy is not blocked; texts=%v", tt.Texts())
			}

			// The closed trigger shows only the chosen policy: the four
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
			if !tt.HasText(applyable) {
				t.Fatalf("copy policy did not restage the plan; texts=%v", tt.Texts())
			}

			// Overwrite and skip keep their own indices; the trigger shows the
			// current choice, so clicking it reopens the drop-down.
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
			// presented as overwrite and not rewritten without a real choice.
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
// either fully shown by the equal-width segmented control or moved into an
// equally indexed drop-down, and that switching sources still resets the
// policy and the staged plan. The segmented branch re-derives the width the
// longest label needs, because every cell is the same width.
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
			column := gr63ImportSelectorColumnWidth()
			panelLeft := float32(1024-gr63ImportModalWidth) / 2
			panelRight := panelLeft + gr63ImportModalWidth

			var segmented bool
			var longest float32
			tt := ui.NewTester(func(c *ui.Context) {
				longest = 0
				for _, label := range labels {
					w, _ := c.MeasureText(0, ui.Span{Text: label, Size: 13, Weight: 600})
					longest = maxf(longest, w)
				}
				segmented = gr63ImportSourceSegmentedFits(c, labels)
				a.InteropView(c)
			}, 1024, 660)
			tt.Frame()

			if segmented {
				need := float32(len(labels))*(longest+2*gr63ImportCellPadding) +
					float32(len(labels)-1)*gr63ImportCellGap + 2*gr63ImportTrackInset
				if need > column+0.5 {
					t.Fatalf("segmented source needs %g DIP in a %g column: labels=%q", need, column, labels)
				}
				for _, label := range labels {
					r, ok := tt.Find(label)
					if !ok || r.W <= 0 || r.H <= 0 {
						t.Fatalf("segmented source label %q missing: %+v ok=%v texts=%v", label, r, ok, tt.Texts())
					}
					if r.X < panelLeft-0.5 || r.X+r.W > panelRight+0.5 {
						t.Fatalf("segmented source label %q leaves the modal: %+v", label, r)
					}
				}
			} else {
				// A closed drop-down shows the current label only.
				if _, ok := tt.Find(im.SourcePostman); !ok {
					t.Fatalf("source trigger does not show the Postman source; texts=%v", tt.Texts())
				}
				for _, hidden := range []string{im.SourceCURL, im.SourcePortableBundle} {
					if tt.HasText(hidden) {
						t.Fatalf("source %q visible while the drop-down is closed; texts=%v", hidden, tt.Texts())
					}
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
