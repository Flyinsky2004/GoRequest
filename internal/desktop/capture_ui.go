package desktop

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

// GR53BuildCaptureProjectMenuItems adds the Traffic Capture entry to the
// Project menu.
func (a *App) GR53BuildCaptureProjectMenuItems(mm *ui.Menu) {
	if a == nil || mm == nil {
		return
	}
	if mm.Item(a.gr53CaptureMsg().MenuLabel).Chosen() {
		a.GR53OpenCapture()
	}
}

// captureWorkspace replaces the entire request split. Wide windows use a fixed
// history sidebar plus a scrollable result pane; the settings that used to sit
// in the old config column now live in a scrollable settings sheet opened from
// the sidebar. Compact windows keep one scroll owner so the record list cannot
// trap the wheel, and collapse history below a toggle while leaving the
// Start/Stop/Clear/Diagnostics actions pinned in the header.
func (a *App) captureWorkspace(c *ui.Context, p uikit.Palette) {
	ctrl, m := a.capture, a.gr53CaptureMsg()
	width, _ := c.Size()
	ui.Column(c).Key("capture-workspace").FillWidth().Grow(1).MinHeight(0).Background(p.BG).Children(func() {
		a.gr64ObserveHelperStartError(ctrl)
		// Narrow windows stack title and the four header actions on separate
		// rows so Start/Stop/Clear/Copy Diagnostics stay inside the viewport.
		a.gr53RenderCaptureHeader(c, p, m, ctrl, width < 680)
		if width < 840 {
			ui.Scroll(c).Key("capture-page").Grow(1).MinHeight(0).FillWidth().TrackScroll(&ctrl.pageScroll).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Padding(14).Children(func() {
					a.gr60RenderCaptureNarrowPanel(c, p, m, ctrl)
					a.gr53RenderCaptureResults(c, p, m, ctrl, true)
				})
			})
			return
		}
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			a.gr60RenderCaptureHistorySidebar(c, p, m, ctrl)
			ui.Box(c).Width(1).FillHeight().Background(p.Hairline)
			a.gr53RenderCaptureResults(c, p, m, ctrl, false)
		})
	})
}

func (a *App) gr53RenderCaptureHeader(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, compact bool) {
	canStart := !ctrl.isFrozen()
	if runtime.GOOS == "darwin" &&
		(ctrl.selectedMode() == capture.ModeTUN || ctrl.selectedMode() == capture.ModePassive) {
		canStart = canStart && ctrl.helper.ready()
	}
	if ctrl.selectedMode() == capture.ModePassive {
		// Passive needs a concrete interface; the target filter stays optional.
		canStart = canStart && ctrl.passiveReady()
	}
	canStop := ctrl.session != nil && !ctrl.stopping
	canClear := len(ctrl.snapshot.Records) > 0 || (ctrl.session != nil && ctrl.snapshot.Active > 0)

	title := func() {
		ui.Text(c, m.Title).FontSize(16).FontWeight(700).TextColor(p.Text).SingleLine().MinWidth(0).Ellipsis("…")
	}
	actions := func() {
		if uikit.ActionCursor(uikit.PrimaryButton(c, m.Start).Disabled(!canStart)).Clicked() {
			a.GR53CaptureStart()
			a.gr64AfterCaptureStart(ctrl)
		}
		if uikit.ActionCursor(ui.Button(c, m.Stop).Disabled(!canStop)).Clicked() {
			a.GR53CaptureStop()
		}
		if uikit.ActionCursor(ui.Button(c, m.Clear).Disabled(!canClear)).Clicked() {
			a.GR53CaptureClear()
		}
		if uikit.ActionCursor(ui.Button(c, m.CopyDiagnostics)).Clicked() {
			a.GR53CaptureCopyDiagnostics(c)
		}
	}
	width, _ := c.Size()
	needsIface := ctrl.archive == nil && ctrl.selectedMode() == capture.ModePassive && !ctrl.passiveReady()
	ui.Column(c).FillWidth().Shrink(0).Padding(10, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(p.Hairline).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			title()
			a.gr64RenderHeaderModeSelect(c, p, m, ctrl)
			gr53RenderCaptureStateBadge(c, p, m, ctrl.displayState())
			if compact {
				// Mode and state stay on the title row; the access text and the
				// action row wrap below so nothing leaves a narrow viewport.
				ui.Box(c).Grow(1)
				return
			}
			a.gr62cRenderAccessInline(c, p, m, ctrl)
			if needsIface && width >= 920 {
				a.gr64RenderPassiveMissingAction(c, p, m, ctrl)
			}
			ui.Box(c).Grow(1)
			actions()
		})
		if compact {
			a.gr62cRenderAccessRow(c, p, m, ctrl)
			if needsIface {
				ui.Row(c).FillWidth().Children(func() {
					a.gr64RenderPassiveMissingAction(c, p, m, ctrl)
				})
			}
			ui.Row(c).Gap(8).Children(actions)
		} else if needsIface && width < 920 {
			ui.Row(c).FillWidth().Children(func() {
				a.gr64RenderPassiveMissingAction(c, p, m, ctrl)
			})
		}
	})
}

func gr53RenderCaptureStateBadge(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, state capture.State) {
	tone := uikit.NoticeNeutral
	switch state {
	case capture.Starting, capture.Stopping:
		tone = uikit.NoticeWarning
	case capture.Running:
		tone = uikit.NoticeSuccess
	case capture.Failed:
		tone = uikit.NoticeDanger
	}
	fg, bg, border := uikit.NoticeColors(p, tone)
	ui.Row(c).Padding(2, 8).Radius(4).Background(bg).BorderWidth(1).BorderColor(border).Shrink(0).Children(func() {
		ui.Text(c, gr53CaptureStateLabel(m, state)).FontSize(11).FontWeight(700).TextColor(fg).SingleLine()
	})
}

func (a *App) gr53RenderCaptureConfigCard(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	a.gr64RenderCaptureConfigCard(c, p, m, ctrl, false)
}

func (a *App) gr64RenderCaptureConfigCard(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow bool) {
	frozen := ctrl.isFrozen()
	mode, exit := ctrl.selectedMode(), ctrl.selectedExit()
	field := func(label string, control func()) {
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(p.Text)
			control()
		})
	}
	input := func(draft *string, value, placeholder, label string) {
		if frozen {
			draft = &value
		}
		in := uikit.TextInput(c, draft).Font("monospace").FillWidth().Placeholder(placeholder).Label(label).Disabled(frozen)
		if in.Changed() {
			ctrl.startErr = nil
		}
	}
	ui.Column(c).FillWidth().Gap(12).Children(func() {
		field(m.ModeLabel, func() {
			idx := ctrl.modeIndex
			if narrow {
				if gr64StackedChoices(c, p, &idx, []string{m.ModeProxy, m.ModeTUN, m.ModePassive}, frozen) {
					a.GR53CaptureSetMode([]capture.Mode{capture.ModeProxy, capture.ModeTUN, capture.ModePassive}[idx])
				}
				return
			}
			seg, changed := uikit.Segments(c, p, &idx, []uikit.TabEntry{
				{Label: m.ModeProxy, Disabled: frozen},
				{Label: m.ModeTUN, Disabled: frozen},
				{Label: m.ModePassive, Disabled: frozen},
			})
			seg.FillWidth()
			if changed && !frozen {
				a.GR53CaptureSetMode([]capture.Mode{capture.ModeProxy, capture.ModeTUN, capture.ModePassive}[idx])
			}
		})
		switch mode {
		case capture.ModeProxy:
			field(m.ListenPortLabel, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
					ui.Text(c, m.ListenLoopbackPrefix).Font("monospace").FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						input(&ctrl.listenPortText, ctrl.displayListenPort(), m.ListenPortPlaceholder, m.ListenPortLabel)
					})
				})
			})
			if ctrl.snapshot.State == capture.Running && ctrl.snapshot.ListenAddr != "" {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf(m.ListenAddrActiveFmt, ctrl.snapshot.ListenAddr)).
						FontSize(12).FontWeight(600).TextColor(p.Success).MinWidth(0).
						SingleLine().Ellipsis("…")
					a.copyAddrIconButton(c, p, m, ctrl.snapshot.ListenAddr)
				})
			} else {
				ui.Text(c, m.ListenAddrIdle).FontSize(12).TextColor(p.Muted)
			}
		case capture.ModeTUN:
			field(m.ScopeLabel, func() {
				idx := ctrl.selectedScopeIndex()
				if narrow {
					if gr64StackedChoices(c, p, &idx, []string{m.ScopeSingleLabel, m.ScopeAllPublicLabel}, frozen) {
						a.GR53CaptureSetScope([]capture.Scope{capture.ScopeSingleIPv4, capture.ScopeAllPublicIPv4}[idx])
					}
					return
				}
				seg, changed := uikit.Segments(c, p, &idx, []uikit.TabEntry{
					{Label: m.ScopeSingleLabel, Disabled: frozen},
					{Label: m.ScopeAllPublicLabel, Disabled: frozen},
				})
				seg.FillWidth()
				if changed && !frozen {
					a.GR53CaptureSetScope([]capture.Scope{capture.ScopeSingleIPv4, capture.ScopeAllPublicIPv4}[idx])
				}
			})
			if ctrl.selectedScope() == capture.ScopeAllPublicIPv4 {
				ui.Text(c, m.TUNTargetAllPublicHint).FontSize(11).TextColor(p.Muted)
			} else {
				field(m.TargetIPv4Label, func() {
					input(&ctrl.targetIPv4Text, ctrl.displayTargetIPv4(), m.TargetIPv4Placeholder, m.TargetIPv4Label)
				})
				target := strings.TrimSpace(ctrl.displayTargetIPv4())
				cfg := capture.Config{Mode: capture.ModeTUN, TargetIPv4: target, Exit: capture.Direct}
				if cfg.Validate() == nil {
					ui.Text(c, fmt.Sprintf(m.TUNTargetActiveFmt, target)).FontSize(12).FontWeight(600).TextColor(p.Info)
				} else {
					ui.Text(c, m.TUNTargetUnset).FontSize(12).TextColor(p.Muted)
				}
			}
		case capture.ModePassive:
			a.gr61RenderPassiveConfig(c, p, m, ctrl)
		}
		if mode != capture.ModePassive {
			field(m.ExitLabel, func() {
				idx := ctrl.exitIndex
				if narrow {
					if gr64StackedChoices(c, p, &idx, []string{m.ExitDirect, m.ExitHTTPProxy, m.ExitSOCKS5}, frozen) {
						a.GR53CaptureSetExit([]capture.Exit{capture.Direct, capture.HTTPProxy, capture.SOCKS5}[idx])
					}
					return
				}
				seg, changed := uikit.Segments(c, p, &idx, []uikit.TabEntry{
					{Label: m.ExitDirect, Disabled: frozen}, {Label: m.ExitHTTPProxy, Disabled: frozen},
					{Label: m.ExitSOCKS5, Disabled: frozen},
				})
				seg.FillWidth()
				if changed && !frozen {
					a.GR53CaptureSetExit([]capture.Exit{capture.Direct, capture.HTTPProxy, capture.SOCKS5}[idx])
				}
			})
			if exit != capture.Direct {
				placeholder := m.UpstreamProxyHolder
				if mode == capture.ModeTUN {
					placeholder = m.UpstreamTUNHolder
				}
				field(m.UpstreamLabel, func() {
					input(&ctrl.upstreamText, ctrl.displayUpstream(), placeholder, m.UpstreamLabel)
				})
				ui.Text(c, m.ScopeUpstreamNotice).FontSize(11).TextColor(p.Muted)
			}
		}
		if frozen {
			uikit.HintText(c, p, uikit.NoticeInfo, m.ConfigFrozenHint)
		}
	})
}

// copyAddrIconButton is the value-side copy action for the active listen
// address: an icon with an accessible Label and a Tooltip. Diagnostics copying
// stays the global action in the header.
func (a *App) copyAddrIconButton(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, addr string) {
	e := uikit.ActionCursor(ui.ButtonBase(c).Size(24, 24).Radius(6).Center().Shrink(0)).Label(m.CopyAddr)
	hovered := e.Hovered()
	bg := ui.Transparent
	switch {
	case e.Pressed():
		bg = p.Press
	case hovered:
		bg = p.Hover
	}
	e.Background(e.AnimateColor("capture-copy-addr-bg", bg, uikit.AnimTabHover))
	e.Tooltip(m.CopyAddr)
	e.Children(func() {
		col := p.Muted
		if hovered {
			col = p.Text
		}
		ui.Icon(c, uikit.IconCopy).FontSize(14).TextColor(col)
	})
	if e.Clicked() {
		a.copyToClipboard(c, addr)
	}
}

func (a *App) gr53RenderCaptureBanners(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	if ctrl.stopTimedOut {
		uikit.NoticeBanner(c, p, uikit.NoticeWarning, m.StopTimeoutNotice)
	}
	if ctrl.cleanupFailed {
		notice := m.CleanupFailedNotice
		// Cleanup belongs to the stopped session even after a draft mode switch.
		if ctrl.hasFrozenCfg && ctrl.frozenCfg.Mode == capture.ModePassive {
			notice = m.PassiveCleanup
		}
		uikit.NoticeBanner(c, p, uikit.NoticeDanger, notice)
	}
	if err := ctrl.displayError(); err != nil && !errors.Is(err, capture.ErrCleanup) {
		uikit.NoticeBanner(c, p, uikit.NoticeDanger, captureModeErrorText(m, ctrl.selectedMode(), err))
	}
	if ctrl.diagFeedback != "" {
		tone := uikit.NoticeSuccess
		if ctrl.diagFeedbackErr {
			tone = uikit.NoticeDanger
		}
		uikit.NoticeBanner(c, p, tone, ctrl.diagFeedback)
	}
}

func (a *App) gr53RenderCaptureScopeCard(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	mode := ctrl.selectedMode()
	exit := ctrl.selectedExit()

	ui.Column(c).FillWidth().Gap(4).Padding(10).Background(p.Sidebar).Radius(8).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
		ui.Text(c, m.ScopeTitle).FontSize(12).FontWeight(700).TextColor(p.Text)
		allPublic := mode == capture.ModeTUN && ctrl.selectedScope() == capture.ScopeAllPublicIPv4
		switch {
		case mode == capture.ModeProxy:
			ui.Text(c, m.ScopeProxyNotice).FontSize(11).TextColor(p.Muted)
		case mode == capture.ModePassive:
			ui.Text(c, m.ScopePassiveNotice).FontSize(11).TextColor(p.Muted)
			ui.Text(c, m.ScopePassivePlatformNotice).FontSize(11).TextColor(p.Muted)
		case allPublic:
			ui.Text(c, m.ScopeTUNAllPublicNotice).FontSize(11).TextColor(p.Muted)
		default:
			ui.Text(c, m.ScopeTUNNotice).FontSize(11).TextColor(p.Muted)
		}
		if mode == capture.ModeTUN && exit != capture.Direct {
			notice := m.ScopeTUNUDPProxyNotice
			if allPublic {
				notice = m.ScopeAllPublicUDPProxyNotice
			}
			uikit.NoticeBanner(c, p, uikit.NoticeWarning, notice)
		}
		ui.Text(c, m.ScopeCommonNotice).FontSize(11).TextColor(p.Muted)
		ui.Text(c, m.ScopeHTTPSNotice).FontSize(11).TextColor(p.Muted)
	})
}

func (a *App) gr53RenderCaptureResults(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow bool) {
	m2 := a.gr62cMsg()
	// In offline browsing the record list comes from the opened archive while
	// the live session keeps running in the background untouched.
	sourceActive, sourceRecords := ctrl.snapshot.ActiveFlows, ctrl.snapshot.Records
	activeCount, recordsTotal := ctrl.snapshot.Active, len(ctrl.snapshot.Records)
	if ctrl.archive != nil {
		sourceActive, sourceRecords = nil, ctrl.archive.Records
		activeCount, recordsTotal = 0, len(ctrl.archive.Records)
	}
	appFilter := ctrl.selectedAppFilter()
	searchField := ctrl.selectedSearchField()
	sourceActive = gr59FilterRecordsByApp(sourceActive, appFilter)
	sourceRecords = gr59FilterRecordsByApp(sourceRecords, appFilter)
	// ActiveFlows arrive oldest-first; the shared helper walks from the end so
	// live rows show newest-first above the retained records.
	visibleActive, activeMatched := gr63CaptureVisibleRecordsForField(sourceActive, ctrl.filterText, searchField, gr53CaptureMaxRenderRows)
	visible, matched := gr63CaptureVisibleRecordsForField(sourceRecords, ctrl.filterText, searchField, gr53CaptureMaxRenderRows)
	filtering := ctrl.hasActiveSearchFilters()

	pane := ui.Column(c).Gap(10)
	if narrow {
		pane.FillWidth()
	} else {
		pane.Grow(1).MinWidth(0).FillHeight().Padding(16)
	}
	pane.Children(func() {
		// Start/stop/cleanup/diagnostic banners belong to the main panel, not
		// only to the settings sheet, so an error is visible where Start lives.
		a.gr53RenderCaptureBanners(c, p, m, ctrl)
		if ctrl.archive != nil {
			a.gr59RenderCaptureOfflineBanner(c, p, m, ctrl)
		}
		windowWidth, _ := c.Size()
		countsSameRow := gr63ResultsTitleCountsFit(c, m, m2, narrow, windowWidth, activeCount, recordsTotal)
		counts := func() {
			ui.Text(c, fmt.Sprintf(m.ActiveFlowsFmt, activeCount)).FontSize(11).TextColor(p.Muted).SingleLine()
			ui.Text(c, fmt.Sprintf(m.RecordsSummaryFmt, recordsTotal, capture.MaxRecords)).FontSize(11).TextColor(p.Muted).SingleLine()
		}
		ui.Row(c).FillWidth().Gap(gr63ResultsTitleGap).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.ResultsTitle).FontSize(14).FontWeight(700).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			a.gr62cRenderDensitySwitch(c, p, ctrl)
			if countsSameRow {
				counts()
			}
		})
		if !countsSameRow {
			// Keep the title and the full-width density switch on their row and
			// move the counts below it instead of squeezing either control.
			ui.Row(c).FillWidth().Gap(gr63ResultsTitleGap).AlignItems(ui.Center).Justify(ui.End).Children(counts)
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			hasPackets := ctrl.packetCount() > 0
			if uikit.ActionCursor(ui.Button(c, m.ExportPCAP).Disabled(!hasPackets || ctrl.exporting)).Clicked() {
				a.GR59CaptureExportPCAP()
			}
			if uikit.ActionCursor(ui.Button(c, m.OpenPCAP).Disabled(ctrl.opening)).Clicked() {
				a.GR59CaptureOpenPCAP()
			}
			if uikit.ActionCursor(ui.Button(c, m.SaveHistory).Disabled(!hasPackets || ctrl.historyBusy)).Clicked() {
				a.GR59CaptureSaveHistory()
			}
		})
		a.gr60RenderCaptureAutoSaveRow(c, p, m)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.AppFilterLabel).FontSize(11).TextColor(p.Muted).Shrink(0)
			idx := ctrl.appFilterIndex
			entries := make([]uikit.TabEntry, 0, len(gr59CaptureAppFilters))
			for _, label := range gr59CaptureAppFilterLabels(m) {
				entries = append(entries, uikit.TabEntry{Label: label})
			}
			seg, changed := uikit.Segments(c, p, &idx, entries)
			seg.Grow(1).MinWidth(0)
			if changed {
				ctrl.setAppFilterIndex(idx)
			}
		})
		a.gr63RenderCaptureSearchBar(c, p, m, ctrl, narrow, filtering, activeMatched+matched)
		if matched > len(visible) {
			uikit.HintText(c, p, uikit.NoticeInfo, fmt.Sprintf(m.RenderCapFmt, len(visible), matched, capture.MaxRecords))
		}

		rows := func() {
			if len(visibleActive) == 0 && len(visible) == 0 {
				if !filtering && recordsTotal == 0 && activeCount == 0 {
					if ctrl.archive != nil {
						ui.Text(c, m.OfflineEmpty).FontSize(12).TextColor(p.Muted).Padding(12, 0)
						return
					}
					// Explain the mode-specific way to produce the first flow,
					// then keep the existing in-memory privacy notice.
					ui.Text(c, gr62cNoRecordsNext(m2, ctrl.selectedMode())).
						FontSize(12).TextColor(p.Muted).Padding(12, 0)
					ui.Text(c, m.NoRecords).FontSize(11).TextColor(p.Muted).Padding(0, 0, 6, 0)
					return
				}
				ui.Text(c, m.NoMatchingRecords).FontSize(12).TextColor(p.Muted).Padding(12, 0)
				return
			}
			// Live flows render first (newest first) above finished records;
			// they are never hidden behind the "no records yet" empty state.
			for i, rec := range visibleActive {
				a.gr59RenderCaptureRecordRow(c, p, m, ctrl, i, rec, narrow, true)
			}
			for i, rec := range visible {
				a.gr59RenderCaptureRecordRow(c, p, m, ctrl, len(visibleActive)+i, rec, narrow, false)
			}
		}
		recordList := func() {
			ui.Scroll(c).Key("capture-records").Grow(1).MinHeight(0).FillWidth().TrackScroll(&ctrl.recordsScroll).
				Bind(&ctrl.recordsPaneRef).Children(func() {
				ui.Column(c).FillWidth().Gap(gr62cRecordRowGap).Children(rows)
			})
		}
		dockInspect := ctrl.hasSelFlow && !a.gr60InspectModalPref()
		if narrow {
			rows()
			if dockInspect {
				a.gr59RenderCaptureInspect(c, p, m, ctrl, true, false)
			}
		} else if dockInspect {
			// The record list and the docked detail share the remaining height
			// through a draggable split (UX12). The detail panel keeps its title
			// row fixed and scrolls only its body when the pane is short.
			inspectPane := func() {
				ui.Column(c).Grow(1).MinHeight(0).FillWidth().Bind(&ctrl.inspectPaneRef).Children(func() {
					a.gr59RenderCaptureInspect(c, p, m, ctrl, false, false)
				})
			}
			splitHeight := ctrl.dockSplitRef.Bounds(c).H
			eff := gr62cClampDockPct(ctrl.dockPct, splitHeight)
			ctrl.dockPctEffective = eff
			split := ui.SplitVerticalPercent(c, &ctrl.dockPctEffective, recordList, inspectPane).
				Grow(1).FillWidth().MinHeight(0).Bind(&ctrl.dockSplitRef)
			// The splitter writes the share only on a real move; folding it in
			// as a delta keeps a temporary height clamp out of the preference.
			if moved := ctrl.dockPctEffective; moved != eff {
				ctrl.dockPct = gr62cApplyDockMove(ctrl.dockPct, eff, moved)
			}
			if split.DoubleClicked() {
				ctrl.dockPct = gr62cDefaultDockPct
				ctrl.dockPctEffective = gr62cDefaultDockPct
			}
		} else {
			recordList()
		}
	})
}

const (
	// gr63NarrowPagePadding and gr63WideResultsPadding are the horizontal page
	// paddings around the results pane in the narrow and wide layouts.
	gr63NarrowPagePadding  float32 = 14
	gr63WideResultsPadding float32 = 16
	gr63ResultsTitleGap    float32 = 8
	gr63WideHistoryDivider float32 = 1
)

// gr63ResultsTitleCountsFit reports whether the results title, the density
// switch and both count labels fit on one row at the current window width.
// The wide layout subtracts the fixed history sidebar, its divider and the
// results pane padding; the narrow layout subtracts the page padding. When
// they do not fit, the caller moves the counts to their own row so neither
// the title nor the switch is squeezed.
func gr63ResultsTitleCountsFit(c *ui.Context, m *gr53CaptureMessages, m2 *gr62cCaptureMessages, narrow bool, windowWidth float32, activeCount, recordsTotal int) bool {
	available := windowWidth - 2*gr63NarrowPagePadding
	if !narrow {
		available = windowWidth - gr60CaptureHistorySidebarWidth - gr63WideHistoryDivider - 2*gr63WideResultsPadding
	}
	// The title is painted at 700 weight while the counts inherit the theme's,
	// so each is measured at the weight it actually renders at.
	textWidth := func(text string, size float32, weight int) float32 {
		w, _ := c.MeasureText(0, ui.Span{Text: text, Size: size, Weight: weight})
		return w
	}
	need := textWidth(m.ResultsTitle, 14, 700) + gr63ResultsTitleGap +
		gr63DensitySwitchWidth(c, m2) + gr63ResultsTitleGap +
		textWidth(fmt.Sprintf(m.ActiveFlowsFmt, activeCount), 11, 0) + gr63ResultsTitleGap +
		textWidth(fmt.Sprintf(m.RecordsSummaryFmt, recordsTotal, capture.MaxRecords), 11, 0)
	return need <= available
}

// gr59RenderCaptureOfflineBanner shows the opened archive summary and the
// explicit way back to the still-running live session.
func (a *App) gr59RenderCaptureOfflineBanner(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	if ctrl == nil || ctrl.archive == nil {
		return
	}
	fg, bg, border := uikit.NoticeColors(p, uikit.NoticeInfo)
	name := ctrl.archive.Name
	if name == "" {
		name = "—"
	}
	ui.Row(c).FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).Radius(6).
		Background(bg).BorderWidth(1).BorderColor(border).Children(func() {
		ui.Text(c, m.OfflineBadge).FontSize(11).FontWeight(700).TextColor(fg).Shrink(0)
		ui.Text(c, fmt.Sprintf(m.OfflineBannerFmt, name, len(ctrl.archive.Records), len(ctrl.archive.Packets))).
			FontSize(12).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if uikit.ActionCursor(ui.Button(c, m.BackToLive)).Clicked() {
			a.GR59CaptureBackToLive()
		}
	})
}

// gr59RenderCaptureHistoryPanel lists every locally stored capture archive
// with open, inline rename and delete actions.
func (a *App) gr59RenderCaptureHistoryPanel(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, m.HistoryPanelTitle).FontSize(14).FontWeight(700).TextColor(p.Text)
		ui.Text(c, m.HistoryNote).FontSize(11).TextColor(p.Muted)
		if ctrl.historyErr != "" {
			uikit.NoticeBanner(c, p, uikit.NoticeDanger, ctrl.historyErr)
		}
		if len(ctrl.historyEntries) == 0 {
			ui.Text(c, m.HistoryEmpty).FontSize(12).TextColor(p.Muted).Padding(12, 0)
			return
		}
		for i, entry := range ctrl.historyEntries {
			a.gr59RenderCaptureHistoryRow(c, p, m, ctrl, i, entry)
		}
	})
}

func (a *App) gr59RenderCaptureHistoryRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, idx int, entry capture.HistoryEntry) {
	ui.Column(c).Key(fmt.Sprintf("gr59-history-%d", idx)).FillWidth().Gap(4).Padding(8, 10).
		Background(p.BG).Radius(6).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
		if ctrl.historyRenameID == entry.ID {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				in := uikit.TextInput(c, &ctrl.historyRenameText).Grow(1).MinWidth(0).Label(m.HistoryRename)
				if in.Submitted() {
					a.GR59CaptureCommitHistoryRename()
				}
				if uikit.ActionCursor(uikit.PrimaryButton(c, m.HistoryRenameConfirm).Disabled(ctrl.historyBusy)).Clicked() {
					a.GR59CaptureCommitHistoryRename()
				}
				if uikit.ActionCursor(ui.Button(c, m.HistoryRenameCancel)).Clicked() {
					a.GR59CaptureCancelHistoryRename()
				}
			})
			return
		}
		// Name and timestamp get their own full-width lines; the three actions
		// live on a separate row so English labels cannot squeeze the name in
		// the narrow history sidebar.
		ui.Text(c, entry.Name).FontSize(12).FontWeight(600).TextColor(p.Text).
			FillWidth().SingleLine().Ellipsis("…").Tooltip(entry.Name)
		ui.Text(c, gr59CaptureHistoryMeta(m, entry)).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if uikit.ActionCursor(ui.Button(c, m.HistoryOpen).Disabled(ctrl.historyBusy)).Clicked() {
				a.GR59CaptureOpenHistoryEntry(entry.ID)
			}
			if uikit.ActionCursor(ui.Button(c, m.HistoryRename).Disabled(ctrl.historyBusy)).Clicked() {
				a.GR59CaptureStartHistoryRename(entry)
			}
			if uikit.ActionCursor(ui.Button(c, m.HistoryDelete).Disabled(ctrl.historyBusy)).Clicked() {
				a.GR59CaptureDeleteHistoryEntry(entry.ID)
			}
		})
	})
}

func gr59CaptureHistoryMeta(m *gr53CaptureMessages, entry capture.HistoryEntry) string {
	mode, scope := m.HistoryModeProxy, m.HistoryScopeLoopback
	switch entry.Mode {
	case capture.ModeTUN:
		mode = m.HistoryModeTUN
		scope = m.ScopeSingleLabel
		if capture.Scope(entry.Scope) == capture.ScopeAllPublicIPv4 {
			scope = m.ScopeAllPublicLabel
		}
	case capture.ModePassive:
		mode = m.HistoryModePassive
		scope = m.HistoryScopeInterface
	}
	ts := entry.CreatedAt.Local().Format("2006-01-02 15:04")
	return fmt.Sprintf(m.HistoryEntryMetaFmt, ts, mode, scope, entry.FlowCount, entry.PacketCount, formatByteSize(entry.FileSize))
}

func (a *App) gr59RenderCaptureRecordRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, idx int, rec capture.Record, narrow, active bool) {
	timeText := m.TimeUnknown
	if !rec.Started.IsZero() {
		timeText = rec.Started.Local().Format("15:04:05")
	}
	protoText := gr59RecordBadgeText(m, rec)
	targetText := rec.Target
	if targetText == "" {
		targetText = m.TargetEmpty
	}
	exitText := m.ExitTagPrefix + gr53CaptureExitLabel(m, rec.Exit)
	resultText, resultColor := gr53CaptureRecordOutcome(m, p, rec)
	if active && rec.Error == nil && rec.StatusCode == 0 {
		// An in-flight connection has no outcome yet; the Active tag already
		// describes it, so never paint a premature "OK"/"成功" result.
		resultText = ""
	}
	durText := formatDuration(rec.Duration)
	bytesText := fmt.Sprintf("%s %s  %s %s", m.UpPrefix, formatByteSize(rec.UpBytes), m.DownPrefix, formatByteSize(rec.DownBytes))
	summary := gr59SniffSummary(rec)
	// Local attribution is purely additive: targets that are domains, private
	// addresses, or absent from the database contribute no text.
	if geo := a.gr60GeoForTarget(ctrl, rec.Target); geo != "" {
		if summary != "" {
			summary += " · " + geo
		} else {
			summary = geo
		}
	}
	selected := ctrl != nil && ctrl.hasSelFlow && gr59SameFlow(ctrl.selFlow, rec)

	// The row keeps its identity across frames (flow ID, or the start time for
	// rejected records) so the hover and selected washes animate instead of
	// snapping when the list reorders.
	key := fmt.Sprintf("gr53-rec-%d", rec.ID)
	if rec.ID == 0 {
		key = fmt.Sprintf("gr53-rec-t%d-%d", rec.Started.UnixNano(), idx)
	}
	// Compact is the factory density: a fixed two-line row keeps five records
	// comparable while the docked detail is open. The explicit switch changes
	// only this window's state; nothing forces it back on later frames.
	compact := ctrl != nil && ctrl.density == 0
	// One keyed root per record. The densities only change this row's metrics;
	// a second keyed Column would share the first one's state (MyGo reports
	// two elements under one parent with one key) and take extra space.
	row := ui.Column(c).Key(key).FillWidth().Radius(6).BorderWidth(1)
	if compact {
		row.Height(gr62cCompactRowHeight).Gap(2).Padding(6, 10).Shrink(0)
	} else {
		row.Gap(3).Padding(8, 10)
	}
	rowEl := uikit.ActionCursor(row)
	hovered := rowEl.Hovered()
	bg, border := p.BG, p.Hairline
	switch {
	case selected:
		bg, border = p.Hover, p.Accent
	case hovered:
		bg = p.Hover
	}
	row.Background(row.AnimateColor("gr53-rec-bg", bg, uikit.AnimTabHover)).
		BorderColor(row.AnimateColor("gr53-rec-border", border, uikit.AnimTabHover))
	if rowEl.Clicked() {
		a.GR59CaptureSelectFlow(rec)
	}
	if compact {
		row.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, timeText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
				ui.Row(c).Padding(1, 6).Radius(4).Background(p.Hover).Shrink(0).Children(func() {
					ui.Text(c, protoText).Font("monospace").FontSize(11).FontWeight(700).TextColor(p.Text).SingleLine()
				})
				if active {
					ui.Row(c).Padding(1, 6).Radius(4).Background(p.Hover).Shrink(0).Children(func() {
						ui.Text(c, m.ActiveTag).FontSize(11).FontWeight(700).TextColor(p.Info).SingleLine()
					})
				}
				ui.Text(c, targetText).Font("monospace").FontSize(12).FontWeight(600).TextColor(p.Text).
					SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…").Tooltip(targetText)
			})
			// Method/path stay next to the outcome and duration; the byte
			// counters keep the row's right edge. A long summary ellipsizes
			// instead of pushing those fields apart.
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if summary != "" {
					ui.Text(c, summary).Font("monospace").FontSize(11).TextColor(p.Muted).
						Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(summary)
				}
				if resultText != "" {
					ui.Text(c, resultText).Font("monospace").FontSize(11).FontWeight(700).TextColor(resultColor).SingleLine().Shrink(0)
				}
				ui.Text(c, durText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
				ui.Box(c).Grow(1)
				ui.Text(c, bytesText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
			})
		})
		return
	}
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, timeText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
			ui.Row(c).Padding(1, 6).Radius(4).Background(p.Hover).Shrink(0).Children(func() {
				ui.Text(c, protoText).Font("monospace").FontSize(11).FontWeight(700).TextColor(p.Text).SingleLine()
			})
			if active {
				ui.Row(c).Padding(1, 6).Radius(4).Background(p.Hover).Shrink(0).Children(func() {
					ui.Text(c, m.ActiveTag).FontSize(11).FontWeight(700).TextColor(p.Info).SingleLine()
				})
			}
			ui.Text(c, targetText).Font("monospace").FontSize(12).FontWeight(600).TextColor(p.Text).
				SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…").Tooltip(targetText)
			if !narrow && resultText != "" {
				ui.Text(c, resultText).Font("monospace").FontSize(11).FontWeight(700).TextColor(resultColor).SingleLine().Shrink(0)
			}
		})
		if summary != "" {
			ui.Text(c, summary).Font("monospace").FontSize(11).TextColor(p.Muted).
				SingleLine().Ellipsis("…").Tooltip(summary)
		}
		if narrow {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if resultText != "" {
					ui.Text(c, resultText).Font("monospace").FontSize(11).FontWeight(700).TextColor(resultColor).SingleLine().Shrink(0)
				}
				ui.Text(c, exitText).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
				ui.Box(c).Grow(1)
				ui.Text(c, durText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
			})
			ui.Text(c, bytesText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine()
		} else {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, exitText).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
				ui.Text(c, durText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
				ui.Box(c).Grow(1)
				ui.Text(c, bytesText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
			})
		}
	})
}

func gr53CaptureRecordOutcome(m *gr53CaptureMessages, p uikit.Palette, rec capture.Record) (string, ui.Color) {
	if rec.Error != nil {
		label := gr53CaptureRowErrorLabel(m, rec.Error)
		if rec.StatusCode >= 100 && rec.StatusCode <= 599 {
			label = fmt.Sprintf(m.ResultHTTPWithErr, rec.StatusCode, label)
		}
		if errors.Is(rec.Error, capture.ErrUDPBlocked) || errors.Is(rec.Error, context.Canceled) {
			return label, p.Warning
		}
		return label, p.Danger
	}
	if rec.StatusCode >= 100 && rec.StatusCode <= 599 {
		return fmt.Sprintf(m.ResultHTTPFmt, rec.StatusCode), uikit.StatusColor(rec.StatusCode, p)
	}
	return m.ResultOK, p.Success
}
