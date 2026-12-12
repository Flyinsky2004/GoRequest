package desktop

import (
	"context"
	"errors"
	"fmt"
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

// GR53CaptureModals renders the per-window Traffic Capture modal when open.
// Dismissing the modal via Close, Escape, or backdrop click stops any active
// session owned by this window.
func (a *App) GR53CaptureModals(c *ui.Context, t *ui.Theme) {
	if a == nil || a.closed {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || !ctrl.open {
		return
	}
	if !ctrl.visible {
		a.GR53CaptureClose()
		return
	}

	m := a.gr53CaptureMsg()
	p := uikit.PaletteFor(t)
	winW, winH := c.Size()
	if winW <= 0 {
		winW = 960
	}
	if winH <= 0 {
		winH = 720
	}
	panelW := max(float32(340), min(float32(940), winW-40))
	panelH := max(float32(300), min(float32(760), winH-56))
	narrow := panelW < 640

	ui.Modal(c, &ctrl.visible, func() {
		ui.Column(c).Width(panelW).Height(panelH).Gap(10).Padding(16).
			Background(p.BG).Radius(12).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
			a.gr53RenderCaptureHeader(c, p, m, ctrl, narrow)

			ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(10).Children(func() {
					a.gr53RenderCaptureConfigCard(c, p, m, ctrl, narrow)
					a.gr53RenderCaptureBanners(c, p, m, ctrl)
					a.gr53RenderCaptureScopeCard(c, p, m, ctrl)
					a.gr53RenderCaptureResults(c, p, m, ctrl, narrow)
				})
			})
		})
	})

	if !ctrl.visible {
		a.GR53CaptureClose()
	}
}

func (a *App) gr53RenderCaptureHeader(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow bool) {
	frozen := ctrl.isFrozen()
	canStop := ctrl.session != nil && !ctrl.stopping
	canClear := len(ctrl.snapshot.Records) > 0 || (ctrl.session != nil && ctrl.snapshot.Active > 0)

	ui.Column(c).FillWidth().Gap(6).Children(func() {
		// Title, state badge, and Close stay on the top row.
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.Title).FontSize(16).FontWeight(700).TextColor(p.Text).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
			gr53RenderCaptureStateBadge(c, p, m, ctrl.displayState())
			ui.Box(c).Grow(1)
			closeBtn := uikit.ActionCursor(ui.Button(c, m.Close)).Shrink(0)
			if closeBtn.Clicked() {
				a.GR53CaptureClose()
			}
		})

		ui.Text(c, m.Subtitle).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")

		// Primary lifecycle actions remain pinned outside the scroll body so
		// Start, Stop, and Clear are always reachable even in narrow/short windows.
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			startBtn := uikit.ActionCursor(uikit.PrimaryButton(c, m.Start).Disabled(frozen)).Shrink(0)
			if startBtn.Clicked() {
				a.GR53CaptureStart()
			}
			stopBtn := uikit.ActionCursor(ui.Button(c, m.Stop).Disabled(!canStop)).Shrink(0)
			if stopBtn.Clicked() {
				a.GR53CaptureStop()
			}
			clearBtn := uikit.ActionCursor(ui.Button(c, m.Clear).Disabled(!canClear)).Shrink(0)
			if clearBtn.Clicked() {
				a.GR53CaptureClear()
			}
			if !narrow {
				ui.Box(c).Grow(1)
				ui.Text(c, fmt.Sprintf(m.ActiveFlowsFmt, ctrl.snapshot.Active)).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
				ui.Text(c, fmt.Sprintf(m.RecordsSummaryFmt, len(ctrl.snapshot.Records), capture.MaxRecords)).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
			}
		})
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

func (a *App) gr53RenderCaptureConfigCard(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow bool) {
	frozen := ctrl.isFrozen()
	mode := ctrl.selectedMode()
	exit := ctrl.selectedExit()

	ui.Column(c).FillWidth().Gap(8).Padding(10).Background(p.Sidebar).Radius(8).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
		// Capture mode selector (Local Proxy / TUN IPv4).
		modeSel := 0
		if mode == capture.ModeTUN {
			modeSel = 1
		}
		modeEntries := []uikit.TabEntry{
			{Label: m.ModeProxy, Disabled: frozen},
			{Label: m.ModeTUN, Disabled: frozen},
		}
		gr53RenderCaptureField(c, p, m.ModeLabel, narrow, func() {
			seg, changed := uikit.Segments(c, p, &modeSel, modeEntries)
			if narrow {
				seg.FillWidth()
			} else {
				seg.Width(260)
			}
			if changed && !frozen {
				if modeSel == 1 {
					a.GR53CaptureSetMode(capture.ModeTUN)
				} else {
					a.GR53CaptureSetMode(capture.ModeProxy)
				}
			}
		})

		// Mode-specific input ONLY: Proxy shows Listen Port; TUN shows Target IPv4.
		if mode == capture.ModeProxy {
			gr53RenderCaptureField(c, p, m.ListenPortLabel, narrow, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
					ui.Text(c, m.ListenLoopbackPrefix).Font("monospace").FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
					if frozen {
						portCopy := ctrl.displayListenPort()
						uikit.TextInput(c, &portCopy).Width(110).Font("monospace").
							Placeholder(m.ListenPortPlaceholder).Label(m.ListenPortLabel).Disabled(true)
					} else {
						in := uikit.TextInput(c, &ctrl.listenPortText).Width(110).Font("monospace").
							Placeholder(m.ListenPortPlaceholder).Label(m.ListenPortLabel)
						if in.Changed() {
							ctrl.startErr = nil
						}
					}
				})
			})
		} else {
			gr53RenderCaptureField(c, p, m.TargetIPv4Label, narrow, func() {
				if frozen {
					targetCopy := ctrl.displayTargetIPv4()
					in := uikit.TextInput(c, &targetCopy).Font("monospace").
						Placeholder(m.TargetIPv4Placeholder).Label(m.TargetIPv4Label).Disabled(true)
					if narrow {
						in.FillWidth()
					} else {
						in.Width(220)
					}
				} else {
					in := uikit.TextInput(c, &ctrl.targetIPv4Text).Font("monospace").
						Placeholder(m.TargetIPv4Placeholder).Label(m.TargetIPv4Label)
					if narrow {
						in.FillWidth()
					} else {
						in.Width(220)
					}
					if in.Changed() {
						ctrl.startErr = nil
					}
				}
			})
		}

		// Egress selector (Direct / HTTP Proxy / SOCKS5).
		exitSel := 0
		switch exit {
		case capture.HTTPProxy:
			exitSel = 1
		case capture.SOCKS5:
			exitSel = 2
		}
		exitEntries := []uikit.TabEntry{
			{Label: m.ExitDirect, Disabled: frozen},
			{Label: m.ExitHTTPProxy, Disabled: frozen},
			{Label: m.ExitSOCKS5, Disabled: frozen},
		}
		gr53RenderCaptureField(c, p, m.ExitLabel, narrow, func() {
			seg, changed := uikit.Segments(c, p, &exitSel, exitEntries)
			if narrow {
				seg.FillWidth()
			} else {
				seg.Width(320)
			}
			if changed && !frozen {
				switch exitSel {
				case 1:
					a.GR53CaptureSetExit(capture.HTTPProxy)
				case 2:
					a.GR53CaptureSetExit(capture.SOCKS5)
				default:
					a.GR53CaptureSetExit(capture.Direct)
				}
			}
		})

		// Upstream proxy address ONLY when HTTP Proxy or SOCKS5 is selected.
		if exit != capture.Direct {
			placeholder := m.UpstreamProxyHolder
			if mode == capture.ModeTUN {
				placeholder = m.UpstreamTUNHolder
			}
			gr53RenderCaptureField(c, p, m.UpstreamLabel, narrow, func() {
				if frozen {
					upCopy := ctrl.displayUpstream()
					uikit.TextInput(c, &upCopy).FillWidth().Font("monospace").
						Placeholder(placeholder).Label(m.UpstreamLabel).Disabled(true)
				} else {
					in := uikit.TextInput(c, &ctrl.upstreamText).FillWidth().Font("monospace").
						Placeholder(placeholder).Label(m.UpstreamLabel)
					if in.Changed() {
						ctrl.startErr = nil
					}
				}
			})
			ui.Text(c, m.ScopeUpstreamNotice).FontSize(11).TextColor(p.Muted)
		}

		// Active listen address (Proxy Running only) or scoped single IPv4 target (TUN).
		if mode == capture.ModeProxy {
			if ctrl.snapshot.State == capture.Running && ctrl.snapshot.ListenAddr != "" {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf(m.ListenAddrActiveFmt, ctrl.snapshot.ListenAddr)).
						Font("monospace").FontSize(12).FontWeight(600).TextColor(p.Success).
						SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
					ui.Box(c).Grow(1)
					copyBtn := uikit.ActionCursor(ui.Button(c, m.CopyAddr)).Shrink(0)
					if copyBtn.Clicked() {
						a.copyToClipboard(c, ctrl.snapshot.ListenAddr)
					}
				})
			} else {
				ui.Text(c, m.ListenAddrIdle).FontSize(12).TextColor(p.Muted)
			}
		} else {
			target := strings.TrimSpace(ctrl.displayTargetIPv4())
			if target != "" {
				ui.Text(c, fmt.Sprintf(m.TUNTargetActiveFmt, target)).
					Font("monospace").FontSize(12).FontWeight(600).TextColor(p.Info).SingleLine().Ellipsis("…")
			} else {
				ui.Text(c, m.TUNTargetUnset).FontSize(12).TextColor(p.Muted)
			}
		}

		if frozen {
			uikit.HintText(c, p, uikit.NoticeInfo, m.ConfigFrozenHint)
		}
	})
}

func gr53RenderCaptureField(c *ui.Context, p uikit.Palette, label string, narrow bool, control func()) {
	if narrow {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, label).FontSize(12).TextColor(p.Muted)
			control()
		})
		return
	}
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(p.Muted).Width(186).Shrink(0).SingleLine()
		ui.Box(c).Grow(1).MinWidth(0).Children(control)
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
}

func (a *App) gr53RenderCaptureScopeCard(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	mode := ctrl.selectedMode()
	exit := ctrl.selectedExit()

	ui.Column(c).FillWidth().Gap(4).Padding(10).Background(p.Sidebar).Radius(8).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
		ui.Text(c, m.ScopeTitle).FontSize(12).FontWeight(700).TextColor(p.Text)
		if mode == capture.ModeProxy {
			ui.Text(c, m.ScopeProxyNotice).FontSize(11).TextColor(p.Muted)
		} else {
			ui.Text(c, m.ScopeTUNNotice).FontSize(11).TextColor(p.Muted)
		}
		if mode == capture.ModeTUN && exit != capture.Direct {
			uikit.NoticeBanner(c, p, uikit.NoticeWarning, m.ScopeTUNUDPProxyNotice)
		}
		ui.Text(c, m.ScopeCommonNotice).FontSize(11).TextColor(p.Muted)
		ui.Text(c, m.ScopeHTTPSNotice).FontSize(11).TextColor(p.Muted)
	})
}

func (a *App) gr53RenderCaptureResults(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow bool) {
	visible, matched := gr53CaptureVisibleRecords(ctrl.snapshot.Records, ctrl.filterText, gr53CaptureMaxRenderRows)
	filtering := strings.TrimSpace(ctrl.filterText) != ""

	ui.Column(c).FillWidth().Gap(8).Children(func() {
		if narrow {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, m.ResultsTitle).FontSize(13).FontWeight(700).TextColor(p.Text)
					ui.Box(c).Grow(1)
					ui.Text(c, fmt.Sprintf(m.ActiveFlowsFmt, ctrl.snapshot.Active)).FontSize(11).TextColor(p.Muted).SingleLine()
					ui.Text(c, fmt.Sprintf(m.RecordsSummaryFmt, len(ctrl.snapshot.Records), capture.MaxRecords)).FontSize(11).TextColor(p.Muted).SingleLine()
				})
				gr53RenderCaptureFilterRow(c, p, m, ctrl, filtering, matched)
			})
		} else {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.ResultsTitle).FontSize(13).FontWeight(700).TextColor(p.Text).Shrink(0)
				if filtering {
					ui.Text(c, fmt.Sprintf(m.FilteredSummaryFmt, matched)).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
				}
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					gr53RenderCaptureFilterRow(c, p, m, ctrl, false, matched)
				})
			})
		}

		if matched > len(visible) {
			uikit.HintText(c, p, uikit.NoticeInfo, fmt.Sprintf(m.RenderCapFmt, len(visible), matched, capture.MaxRecords))
		}

		ui.Column(c).FillWidth().Gap(6).Padding(8).Background(p.Sidebar).Radius(8).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
			if len(ctrl.snapshot.Records) == 0 {
				ui.Text(c, m.NoRecords).FontSize(12).TextColor(p.Muted)
				return
			}
			if len(visible) == 0 {
				ui.Text(c, m.NoMatchingRecords).FontSize(12).TextColor(p.Muted)
				return
			}
			for i, rec := range visible {
				gr53RenderCaptureRecordRow(c, p, m, i, rec, narrow)
			}
		})
	})
}

func gr53RenderCaptureFilterRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, showMatched bool, matched int) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		uikit.TextInput(c, &ctrl.filterText).Grow(1).MinWidth(0).
			Placeholder(m.FilterPlaceholder).Label(m.FilterPlaceholder)
		if showMatched {
			ui.Text(c, fmt.Sprintf(m.FilteredSummaryFmt, matched)).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
		}
		if ctrl.filterText != "" {
			resetBtn := uikit.ActionCursor(ui.Button(c, m.ClearFilter)).Shrink(0)
			if resetBtn.Clicked() {
				ctrl.filterText = ""
			}
		}
	})
}

func gr53RenderCaptureRecordRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, idx int, rec capture.Record, narrow bool) {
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
	durText := formatDuration(rec.Duration)
	bytesText := fmt.Sprintf("%s %s  %s %s", m.UpPrefix, formatByteSize(rec.UpBytes), m.DownPrefix, formatByteSize(rec.DownBytes))

	ui.Column(c).Key(fmt.Sprintf("gr53-rec-%d", idx)).FillWidth().Gap(3).Padding(8, 10).
		Background(p.BG).Radius(6).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, timeText).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
			ui.Row(c).Padding(1, 6).Radius(4).Background(p.Hover).Shrink(0).Children(func() {
				ui.Text(c, protoText).Font("monospace").FontSize(11).FontWeight(700).TextColor(p.Text).SingleLine()
			})
			ui.Text(c, targetText).Font("monospace").FontSize(12).FontWeight(600).TextColor(p.Text).
				SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…").Tooltip(targetText)
			if !narrow {
				ui.Text(c, resultText).Font("monospace").FontSize(11).FontWeight(700).TextColor(resultColor).SingleLine().Shrink(0)
			}
		})
		if narrow {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, resultText).Font("monospace").FontSize(11).FontWeight(700).TextColor(resultColor).SingleLine().Shrink(0)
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
