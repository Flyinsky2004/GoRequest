package desktop

import "github.com/egoist/mygo/ui"

// registerShortcuts wires the window-level shortcuts of §9. Feature-specific
// behavior lives in the files that own it: tabs in tab_bar.go/tab_actions.go,
// the tree in tree_actions.go, KV in request_form.go, undo in undo.go. This file
// only binds keys to those entry points, so it stays a single writer and never
// conflicts with feature work.
//
// Each binding checks the user's per-shortcut toggle (workspace settings). A
// disabled shortcut is not registered at all, so it also does not swallow the
// key from a focused editor.
func (a *App) registerShortcuts(c *ui.Context) {
	// §9: ⌘F searches the response when one is shown, else focuses the sidebar
	// filter. (The response editor's own ⌘F covers the focused-editor case.)
	c.OnShortcut(ui.Cmd, ui.KeyF, func() {
		if ps := a.ps; ps != nil {
			if tab := ps.activeTab(); tab != nil && tab.Kind == "request" &&
				tab.Resp != nil && tab.RespSection == 0 {
				tab.respFindOpen = true
				tab.respFindFocus = true
				return
			}
		}
		a.filterFocus = true
	})
	on := a.shortcutOn
	// Send the active HTTP request once, wherever the focus is inside the
	// workspace (sidebar, URL bar or parameters). The request area no longer
	// registers its own ⌘↩, so one keystroke cannot send twice; dialogs and
	// confirmations are gated inside the dispatcher, and WebSocket/GraphQL tabs
	// keep their own send entries.
	c.OnShortcut(ui.Cmd, ui.KeyEnter, func() { a.gr62nSendActive() })
	// New request tab: a quick in-memory draft focused in the URL bar. The
	// explicit "name first" entry remains in the + menu.
	if on(shortcutNewRequest) {
		c.OnShortcut(ui.Cmd, ui.KeyT, func() { _ = a.gr62nQuickDraft() })
	}
	// Close current tab (dirty tabs still go through the save/discard flow).
	if on(shortcutCloseTab) {
		c.OnShortcut(ui.Cmd, ui.KeyW, func() { a.closeCurrent() })
	}
	// Switch tabs: ⌘1…⌘9 (⌘9 = last).
	if on(shortcutTabSwitch) {
		tabKeys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
		for i, k := range tabKeys {
			n := i + 1
			c.OnShortcut(ui.Cmd, k, func() { a.selectTabIndex(n) })
		}
	}
	// Focus the URL input and select it.
	if on(shortcutFocusURL) {
		c.OnShortcut(ui.Cmd, ui.KeyL, func() { a.focusActiveURL() })
	}
	// Quick open: the sidebar filter is the searchable entry point today.
	if on(shortcutQuickSearch) {
		c.OnShortcut(ui.Cmd, ui.KeyK, func() {
			a.historyView = false
			a.filterFocus = true
		})
	}
	// Environment: edit the current one, else create.
	if on(shortcutEditEnv) {
		c.OnShortcut(ui.Cmd, ui.KeyE, func() {
			if a.ps == nil {
				return
			}
			if a.ps.canEditEnv() {
				a.openEditEnvironment()
			} else {
				a.openNewEnvironment()
			}
		})
	}
	// Toggle the sidebar.
	if on(shortcutToggleSidebar) {
		c.OnShortcut(ui.Cmd, ui.KeyBackslash, func() { a.sidebarHidden = !a.sidebarHidden })
	}
	// Undo the last delete.
	if on(shortcutUndoDelete) {
		c.OnShortcut(ui.Cmd, ui.KeyZ, func() { a.undoLast() })
	}
	// Rename the selected tree row in place.
	if on(shortcutRename) {
		c.OnShortcut(0, ui.KeyF2, func() { a.beginRenameTreeRow() })
	}
}

// selectTabIndex activates the n-th tab (1-based), clamping ⌘9 to the last tab.
func (a *App) selectTabIndex(n int) {
	ps := a.ps
	if ps == nil || len(ps.tabs) == 0 {
		return
	}
	i := n - 1
	if n == 9 {
		i = len(ps.tabs) - 1
	}
	if i < 0 || i >= len(ps.tabs) {
		return
	}
	ps.active = i
}

// focusActiveURL puts the caret in the active request's URL field.
func (a *App) focusActiveURL() {
	if a.ps == nil {
		return
	}
	if tab := a.ps.activeTab(); tab != nil && tab.Kind == "request" {
		tab.focusURL = true
	}
}
