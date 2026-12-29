package desktop

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

// nav belongs to the Requests page. Its tree includes both requests and docs.
func (a *App) nav(c *ui.Context, t *ui.Theme) {
	m := a.msg()
	p := uikit.PaletteFor(t)
	rail := ui.Column(c).Width(a.navWidth).FillHeight()
	// Let the system's sidebar vibrancy show through on a real chrome window;
	// otherwise paint the palette's sidebar face.
	if !c.Vibrancy() {
		rail.Background(p.Sidebar)
	}
	rail.Children(func() {
		// Keep the tree distinct from the top-level Requests workspace.
		ui.Column(c).Padding(6, 10, 6, 10).Children(func() {
			idx := 0
			if a.historyView {
				idx = 1
			}
			if a.gitView {
				idx = 2
			}
			seg, changed := uikit.SimpleSegmented(c, p, &idx, []string{a.gr53CaptureMsg().TreeTab, m.HistoryLabel, a.gitMsg().NavLabel})
			seg.FillWidth()
			if changed {
				a.historyView = idx == 1
				a.gitView = idx == 2
				if a.historyView {
					a.reloadHistory()
				}
			}
		})

		if a.gitView {
			if a.git == nil {
				a.git = newGitController(a)
			}
			a.git.panel(c, t)
		} else if a.historyView {
			a.historyPanel(c, t)
		} else {
			a.filterBox(c, p, m)
			ui.Box(c).Grow(1).FillWidth().Children(func() {
				ui.Scroll(c).Grow(1).FillWidth().Label(m.ProjectContents).TrackScroll(&a.navScroll).Children(func() {
					a.projectContents(c, t)
				})
				uikit.ScrollEdges(c, p, &a.navScroll)
			})
		}

		// Fixed Settings entry.
		ui.Box(c).Height(1).Background(p.Hairline)
		ui.Column(c).Padding(8, 10).Children(func() {
			b := uikit.ActionCursor(ui.Button(c, "")).FillWidth().Tooltip(m.OpenSettingsTip)
			b.Children(func() {
				ui.Icon(c, iconSettings).FontSize(15).TextColor(p.Muted)
				ui.Text(c, m.Settings).SingleLine().Grow(1)
			})
			if b.Clicked() {
				a.showSettings = true
			}
		})
	})
}

// navHeader stays outside the split. Reserve the whole native control band
// above the buttons, including on Windows and when the sidebar is hidden.
func (a *App) navHeader(c *ui.Context, p uikit.Palette) {
	bar := c.TitleBar()
	width, _ := c.Size()
	m := a.gr53CaptureMsg()
	tabWidth := float32(84)
	if m == &gr53CaptureMessagesZh {
		tabWidth = 62
		if width < 260 {
			tabWidth = 44
		}
	}
	stack := width < 132+2*tabWidth
	height := max(float32(52), bar.Height+30)
	if !stack {
		// Grow the header instead of shrinking the tabs: the brand+tabs row
		// keeps its 28-DIP tab hit area and gains 6 DIP of bottom whitespace.
		height = max(float32(58), bar.Height+36)
	}
	ui.Column(c).FillWidth().Shrink(0).Background(p.Sidebar).Children(func() {
		if bar.Height > 0 {
			ui.Box(c).Height(bar.Height).FillWidth().Children(func() {
				windowDragBrand(c, 0)
			})
		}
		ui.Row(c).Height(height-bar.Height).Padding(0, 12).FillWidth().AlignItems(ui.Center).Children(func() {
			windowDragRegion(c).FillHeight().Justify(ui.Center).Padding(0, 8, 0, 0).Children(func() {
				ui.Text(c, "GoRequest").Bold().FontSize(17).TextColor(p.Text).SingleLine()
			})
			if !stack {
				// Leave 6 DIP below the full 28-DIP tab strip. The header is
				// taller in this path, so the extra whitespace never shrinks
				// the tabs or their click area.
				ui.Column(c).Padding(0, 0, 6, 0).Children(func() {
					a.workspaceTabs(c, p, m, tabWidth, 28)
				})
			}
			windowDragSpacer(c, 0)
		})
		if stack {
			// The stacked row already carries its own 6-DIP bottom padding;
			// never add a second gap here.
			ui.Row(c).Padding(0, 12, 6, 12).Children(func() {
				a.workspaceTabs(c, p, m, min(tabWidth, (width-28)/2), 28)
			})
		}
	})
}

func (a *App) workspaceTabs(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, width float32, height float32) {
	selected := a.captureSelected()
	ui.Row(c).Role(ui.RoleTabList).FocusGroup(ui.Horizontal).Height(height).
		Padding(2).Radius(7).Background(p.Hover).Children(func() {
		for i, label := range []string{a.msg().RequestsGroup, m.CaptureTab} {
			active := (i == 1) == selected
			b := uikit.ActionCursor(ui.ButtonBase(c)).Role(ui.RoleTab).Checked(active).
				Label(label).Width(width).FillHeight().Radius(5).Gap(4)
			fg, weight := p.Muted, 500
			switch {
			case active:
				fg, weight = p.Text, 600
				b.Background(p.BG).BorderWidth(1).BorderColor(p.Hairline)
			case b.Hovered():
				fg = p.Text
				b.Background(p.Hover)
			}
			b.Children(func() {
				ui.Text(c, label).FontSize(13).FontWeight(weight).TextColor(fg).SingleLine()
				if i == 1 && a.capture != nil && a.capture.session != nil {
					state := a.capture.displayState()
					dot := p.Warning
					if state == capture.Running {
						dot = p.Success
					}
					ui.Box(c).Size(6, 6).Radius(3).Background(dot).Label(gr53CaptureStateLabel(m, state))
					b.Tooltip(gr53CaptureStateLabel(m, state))
				}
			})
			if b.Clicked() && !active {
				if i == 1 {
					a.GR53OpenCapture()
				} else {
					a.GR53CaptureClose()
				}
			}
		}
	})
}

// filterBox draws the sidebar filter (§3): a 32-tall search row with a live
// match count and Esc to clear. Typing filters the whole tree.
func (a *App) filterBox(c *ui.Context, p uikit.Palette, m *messages) {
	ui.Column(c).Padding(4, 10, 6, 10).Children(func() {
		r := ui.Row(c).Height(32).Radius(9).BorderWidth(1).BorderColor(p.Hairline).
			Background(p.Sidebar).AlignItems(ui.Center).Padding(0, 8).Gap(6)
		r.Children(func() {
			ui.Icon(c, uikit.IconSearch).FontSize(14).TextColor(p.Muted)
			// The placeholder is painted, not an accessible name. Label keeps
			// the filter reachable by name for assistive flows and stable UI
			// tests, which locate it exactly as the user sees it.
			in := ui.TextInput(c, &a.filterQuery).Grow(1).
				Placeholder(m.FilterPlaceholder).Label(m.FilterPlaceholder)
			if a.filterFocus {
				in.Focus()
				a.filterFocus = false
			}
			in.OnShortcut(0, ui.KeyEscape, func() { a.filterQuery = "" })
			if a.filtering() {
				ui.Text(c, strconv.Itoa(a.matchCount())).FontSize(11).TextColor(p.Faint).SingleLine()
			}
		})
	})
}

// matchCount counts matching requests and documents for the filter's hit badge.
func (a *App) matchCount() int {
	if a.ps == nil || a.ps.project == nil {
		return 0
	}
	n := 0
	for _, e := range a.ps.project.Requests {
		if a.reqMatch(e) {
			n++
		}
	}
	for _, d := range a.ps.project.Docs {
		if a.docMatch(d) {
			n++
		}
	}
	return n
}
