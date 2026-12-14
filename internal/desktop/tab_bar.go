package desktop

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/desktop/uikit"
)

// This file draws the open-tab strip above the workspace and the "Open Tabs"
// menu that lists every open request/document for this project. Tabs keep direct
// click switching plus a per-tab close button; right-clicking a tab opens a
// VSCode-like close menu for that tab, and the menu offers a full list with
// switch/close and the close-current/others/all actions.

// tabDisplayLabel is the visible label of a tab: the display title, prefixed by
// its HTTP method when known. Automatically generated request names use the
// endpoint-derived title (GR62-I), so the method appears once; handwritten and
// renamed titles stay verbatim. Dirty tabs add a visible marker.
func tabDisplayLabel(tab *Tab) string {
	if tab == nil {
		return ""
	}
	label := gr62iTabLabel(tab)
	if tab.Kind == "request" && tab.Method != "" {
		label = tab.Method + " " + label
	}
	if tab.Dirty {
		label += " •"
	}
	return label
}

// tabStripMethodColor colors the protocol tag. WebSocket tabs use the neutral
// text color instead of the unknown-method faint gray, so the WS tag stays
// readable beside HTTP method tags.
func tabStripMethodColor(tab *Tab, p uikit.Palette) ui.Color {
	if isWebSocketTab(tab) {
		return wsTabTagColor(p)
	}
	return uikit.MethodColor(tab.Method, p)
}

// tabBar draws the horizontally scrolling tab strip with a trailing "Open Tabs"
// menu, so a narrow window never squeezes the URL/editor area and the active tab
// stays reachable.
func (a *App) tabBar(c *ui.Context, t *ui.Theme, ps *projectState) {
	p := uikit.PaletteFor(t)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Padding(0, 8).
		Background(p.BG).BorderWidth(0, 0, 1, 0).BorderColor(p.Hairline).Children(func() {
		uikit.TabScroll(c, t, func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Role(ui.RoleTabList).Children(func() {
				for _, tab := range ps.tabs {
					a.tabItem(c, t, ps, tab)
				}
			})
		})
		a.openedMenu(c, t, ps)
	})
}

// tabItem uses the shared themed tab while preserving protocol colors and
// the workspace's rename, close and context-menu behavior.
func (a *App) tabItem(c *ui.Context, t *ui.Theme, ps *projectState, tab *Tab) {
	p := uikit.PaletteFor(t)
	if tab.renaming {
		a.tabRenameField(c, p, tab)
		return
	}
	spec := uikit.TabSpec{Title: gr62iTabStripTitle(ps, tab), Active: ps.activeTab() == tab, Dirty: tab.Dirty}
	if tab.Kind == "request" {
		spec.Method = tab.Method
		color := tabStripMethodColor(tab, p)
		spec.MethodColor = &color
	}
	item := uikit.TabItemWithActions(c, p, "tab:"+tabIdentity(tab), spec,
		translate(a.msg().CloseTabTip, tabIdentity(tab)), uikit.TabItemActions{
			OnActivate:    func() { ps.activateTab(tab) },
			OnClose:       func() { a.startClose(ps, []*Tab{tab}) },
			OnDoubleClick: func() { beginTabRename(ps, tab) },
			OnMiddleClick: func() { a.startClose(ps, []*Tab{tab}) },
			OnContextMenu: func(m *ui.Menu) { a.tabContextMenu(m, ps, tab) },
		})
	// The hover hint keeps the full stored name and the redacted address so
	// the shortened automatic title never hides what the tab really is.
	if hint := gr62iTabHint(tab); hint != "" {
		item.Tooltip(hint)
	}
}

// tabContextMenu fills a tab's right-click menu with the VSCode-like close
// actions. The menu targets tab explicitly instead of the active tab, so it
// stays correct when opened by keyboard on a tab that is not active; the
// pointer path already activates the tab before the menu opens. Actions that
// would do nothing are disabled rather than hidden, so the menu keeps a stable
// shape. Every close goes through startClose, so dirty tabs still pause for
// Save/Discard/Cancel.
func (a *App) tabContextMenu(m *ui.Menu, ps *projectState, tab *Tab) {
	ps.activateTab(tab)
	msgs := a.msg()
	i := ps.indexOfTab(tab)
	if m.Item(msgs.CloseTabMenu).Chosen() {
		a.startClose(ps, []*Tab{tab})
	}
	if m.Item(msgs.CloseOthers).Disabled(len(ps.tabs) <= 1).Chosen() {
		a.closeOthers()
	}
	if m.Item(msgs.CloseRight).Disabled(i < 0 || i >= len(ps.tabs)-1).Chosen() {
		a.closeRight(ps, tab)
	}
	if m.Item(msgs.CloseAll).Chosen() {
		a.closeAll()
	}
}

// tabRenameField draws the in-place rename editor over a tab: the method tag
// stays, the title becomes a text field bound to the tab's rename draft. Enter
// commits and Esc cancels.
func (a *App) tabRenameField(c *ui.Context, p uikit.Palette, tab *Tab) {
	ui.Row(c).Key("tab:"+tabIdentity(tab)).Height(uikit.TabHeight).Radius(8).Padding(0, 6).Gap(4).
		AlignItems(ui.Center).MaxWidth(180).Background(p.BG).Children(func() {
		if tab.Kind == "request" && tab.Method != "" {
			ui.Text(c, tab.Method).Font("monospace").FontWeight(700).FontSize(11).
				TextColor(tabStripMethodColor(tab, p)).Width(38).SingleLine()
		}
		in := ui.TextInput(c, &tab.renameText).Grow(1).Height(24).FontSize(13).AutoFocus()
		in.Label(a.msg().Rename)
		in.OnShortcut(0, ui.KeyEscape, func() { cancelTabRename(tab) })
		if in.Submitted() {
			commitTabRename(tab)
		}
	})
}

// openedMenu draws the "Open Tabs" menu button. It lists each open tab with
// Switch/Close and the bulk close actions, and also provides a discoverable
// home for closing when many tabs are open. With only one or two tabs the strip
// itself reaches everything, so the menu is not rendered at all.
func (a *App) openedMenu(c *ui.Context, t *ui.Theme, ps *projectState) {
	if len(ps.tabs) <= 2 {
		return
	}
	labels := uniqueTabLabels(ps)
	msgs := a.msg()
	uikit.MenuButton(c, fmt.Sprintf(msgs.OpenTabsMenu, len(ps.tabs)), func(m *ui.Menu) {
		for i, tab := range ps.tabs {
			label := labels[i]
			activeTab := ps.tabs[ps.active]
			m.Submenu(label, func(sm *ui.Menu) {
				if sm.Item(msgs.SwitchTab).Checked(tab == activeTab).Chosen() {
					ps.activateTab(tab)
				}
				if sm.Item(msgs.CloseTabMenu).Chosen() {
					a.startClose(ps, []*Tab{tab})
				}
			})
		}
		m.Separator()
		if m.Item(msgs.CloseCurrent).Chosen() {
			a.closeCurrent()
		}
		if m.Item(msgs.CloseOthers).Chosen() {
			a.closeOthers()
		}
		if m.Item(msgs.CloseAll).Chosen() {
			a.closeAll()
		}
	})
}

// uniqueTabLabels returns one menu label per tab. Equal automatic titles from
// different hosts first gain their host so the entries stay distinguishable;
// any remaining duplicates get the existing numeric suffix.
func uniqueTabLabels(ps *projectState) []string {
	labels := make([]string, len(ps.tabs))
	bases := make([]string, len(ps.tabs))
	hosts := make([]string, len(ps.tabs))
	groupHosts := map[string]map[string]bool{}
	for i, tab := range ps.tabs {
		bases[i] = tabDisplayLabel(tab)
		hosts[i] = gr62iTabHost(tab)
		if groupHosts[bases[i]] == nil {
			groupHosts[bases[i]] = map[string]bool{}
		}
		if hosts[i] != "" {
			groupHosts[bases[i]][hosts[i]] = true
		}
	}
	used := map[string]bool{}
	for i := range ps.tabs {
		label := bases[i]
		if len(groupHosts[label]) > 1 && hosts[i] != "" {
			label += " · " + hosts[i]
		}
		if used[label] {
			for n := 2; ; n++ {
				candidate := fmt.Sprintf("%s (%d)", label, n)
				if !used[candidate] {
					label = candidate
					break
				}
			}
		}
		used[label] = true
		labels[i] = label
	}
	return labels
}
