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

// captureWorkspace replaces the entire request split. Wide windows keep the
// filter pinned above its own scroll viewport. Compact windows have one scroll
// owner, so the record list cannot trap the wheel below the configuration.
func (a *App) captureWorkspace(c *ui.Context, p uikit.Palette) {
	ctrl, m := a.capture, a.gr53CaptureMsg()
	width, _ := c.Size()
	config := func() {
		a.gr53RenderCaptureBanners(c, p, m, ctrl)
		a.gr53RenderCaptureConfigCard(c, p, m, ctrl)
		if runtime.GOOS == "darwin" && ctrl.selectedMode() == capture.ModeTUN {
			a.captureHelperPanel(c, p, m, ctrl)
		}
		a.gr53RenderCaptureScopeCard(c, p, m, ctrl)
	}
	ui.Column(c).Key("capture-workspace").FillWidth().Grow(1).MinHeight(0).Background(p.BG).Children(func() {
		// Narrow windows stack title and the four header actions on separate
		// rows so Start/Stop/Clear/Copy Diagnostics stay inside the viewport.
		a.gr53RenderCaptureHeader(c, p, m, ctrl, width < 680)
		if width < 840 {
			ui.Scroll(c).Key("capture-page").Grow(1).MinHeight(0).FillWidth().TrackScroll(&ctrl.pageScroll).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Padding(14).Children(func() {
					config()
					a.gr53RenderCaptureResults(c, p, m, ctrl, true)
				})
			})
			return
		}
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Scroll(c).Key("capture-config").Width(356).Shrink(0).FillHeight().TrackScroll(&ctrl.configScroll).Children(func() {
				ui.Column(c).FillWidth().Padding(16).Gap(14).Children(config)
			})
			ui.Box(c).Width(1).FillHeight().Background(p.Hairline)
			a.gr53RenderCaptureResults(c, p, m, ctrl, false)
		})
	})
}

func (a *App) gr53RenderCaptureHeader(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, compact bool) {
	canStart := !ctrl.isFrozen()
	if runtime.GOOS == "darwin" && ctrl.selectedMode() == capture.ModeTUN {
		canStart = canStart && ctrl.helper.ready()
	}
	canStop := ctrl.session != nil && !ctrl.stopping
	canClear := len(ctrl.snapshot.Records) > 0 || (ctrl.session != nil && ctrl.snapshot.Active > 0)

	title := func() {
		ui.Text(c, m.Title).FontSize(16).FontWeight(700).TextColor(p.Text).SingleLine().MinWidth(0).Ellipsis("…")
		gr53RenderCaptureStateBadge(c, p, m, ctrl.displayState())
	}
	actions := func() {
		if uikit.ActionCursor(uikit.PrimaryButton(c, m.Start).Disabled(!canStart)).Clicked() {
			a.GR53CaptureStart()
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
	ui.Column(c).FillWidth().Shrink(0).Padding(10, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(p.Hairline).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			title()
			if !compact {
				ui.Box(c).Grow(1)
				actions()
			}
		})
		if compact {
			ui.Row(c).Gap(8).Children(actions)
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
			seg, changed := uikit.Segments(c, p, &idx, []uikit.TabEntry{
				{Label: m.ModeProxy, Disabled: frozen}, {Label: m.ModeTUN, Disabled: frozen},
			})
			seg.FillWidth()
			if changed && !frozen {
				a.GR53CaptureSetMode([]capture.Mode{capture.ModeProxy, capture.ModeTUN}[idx])
			}
		})
		if mode == capture.ModeProxy {
			field(m.ListenPortLabel, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
					ui.Text(c, m.ListenLoopbackPrefix).Font("monospace").FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						input(&ctrl.listenPortText, ctrl.displayListenPort(), m.ListenPortPlaceholder, m.ListenPortLabel)
					})
				})
			})
			if ctrl.snapshot.State == capture.Running && ctrl.snapshot.ListenAddr != "" {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf(m.ListenAddrActiveFmt, ctrl.snapshot.ListenAddr)).
						FontSize(12).FontWeight(600).TextColor(p.Success).Grow(1).MinWidth(0)
					if uikit.ActionCursor(ui.Button(c, m.CopyAddr)).Clicked() {
						a.copyToClipboard(c, ctrl.snapshot.ListenAddr)
					}
				})
			} else {
				ui.Text(c, m.ListenAddrIdle).FontSize(12).TextColor(p.Muted)
			}
		} else {
			field(m.ScopeLabel, func() {
				idx := ctrl.selectedScopeIndex()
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
		}
		field(m.ExitLabel, func() {
			idx := ctrl.exitIndex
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
		if frozen {
			uikit.HintText(c, p, uikit.NoticeInfo, m.ConfigFrozenHint)
		}
	})
}

func (a *App) gr53RenderCaptureBanners(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	if ctrl.stopTimedOut {
		uikit.NoticeBanner(c, p, uikit.NoticeWarning, m.StopTimeoutNotice)
	}
	if ctrl.cleanupFailed {
		uikit.NoticeBanner(c, p, uikit.NoticeDanger, m.CleanupFailedNotice)
	}
	if err := ctrl.displayError(); err != nil && !errors.Is(err, capture.ErrCleanup) {
		uikit.NoticeBanner(c, p, uikit.NoticeDanger, gr53CaptureErrorText(m, err))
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
	// ActiveFlows arrive oldest-first; the shared helper walks from the end so
	// live rows show newest-first above the retained records.
	visibleActive, activeMatched := gr53CaptureVisibleRecords(ctrl.snapshot.ActiveFlows, ctrl.filterText, gr53CaptureMaxRenderRows)
	visible, matched := gr53CaptureVisibleRecords(ctrl.snapshot.Records, ctrl.filterText, gr53CaptureMaxRenderRows)
	filtering := strings.TrimSpace(ctrl.filterText) != ""

	pane := ui.Column(c).Gap(10)
	if narrow {
		pane.FillWidth()
	} else {
		pane.Grow(1).MinWidth(0).FillHeight().Padding(16)
	}
	pane.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.ResultsTitle).FontSize(14).FontWeight(700).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(c, fmt.Sprintf(m.ActiveFlowsFmt, ctrl.snapshot.Active)).FontSize(11).TextColor(p.Muted).SingleLine()
			ui.Text(c, fmt.Sprintf(m.RecordsSummaryFmt, len(ctrl.snapshot.Records), capture.MaxRecords)).FontSize(11).TextColor(p.Muted).SingleLine()
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			uikit.TextInput(c, &ctrl.filterText).Grow(1).MinWidth(0).Placeholder(m.FilterPlaceholder).Label(m.FilterPlaceholder)
			if filtering {
				ui.Text(c, fmt.Sprintf(m.FilteredSummaryFmt, activeMatched+matched)).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
			}
			if ctrl.filterText != "" {
				if uikit.ActionCursor(ui.Button(c, m.ClearFilter)).Clicked() {
					ctrl.filterText = ""
				}
			}
		})
		if matched > len(visible) {
			uikit.HintText(c, p, uikit.NoticeInfo, fmt.Sprintf(m.RenderCapFmt, len(visible), matched, capture.MaxRecords))
		}

		rows := func() {
			if len(visibleActive) == 0 && len(visible) == 0 {
				hint := m.NoMatchingRecords
				if !filtering && len(ctrl.snapshot.Records) == 0 && len(ctrl.snapshot.ActiveFlows) == 0 {
					hint = m.NoRecords
				}
				ui.Text(c, hint).FontSize(12).TextColor(p.Muted).Padding(12, 0)
				return
			}
			// Live flows render first (newest first) above finished records;
			// they are never hidden behind the "no records yet" empty state.
			for i, rec := range visibleActive {
				gr53RenderCaptureRecordRow(c, p, m, i, rec, narrow, true)
			}
			for i, rec := range visible {
				gr53RenderCaptureRecordRow(c, p, m, len(visibleActive)+i, rec, narrow, false)
			}
		}
		if narrow {
			rows()
		} else {
			ui.Scroll(c).Key("capture-records").Grow(1).MinHeight(0).FillWidth().TrackScroll(&ctrl.recordsScroll).
				Children(func() { ui.Column(c).FillWidth().Gap(6).Children(rows) })
		}
	})
}

func gr53RenderCaptureRecordRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, idx int, rec capture.Record, narrow, active bool) {
	timeText := m.TimeUnknown
	if !rec.Started.IsZero() {
		timeText = rec.Started.Local().Format("15:04:05")
	}
	protoText := gr53CaptureProtocolLabel(rec.Protocol)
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

	ui.Column(c).Key(fmt.Sprintf("gr53-rec-%d", idx)).FillWidth().Gap(3).Padding(8, 10).
		Background(p.BG).Radius(6).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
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
