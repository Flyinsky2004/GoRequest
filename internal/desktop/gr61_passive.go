package desktop

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

// gr61PassiveHistoryScope is the stored scope token of passive interface
// captures. It never claims a TUN scope or a loopback proxy.
const gr61PassiveHistoryScope = "passive_interface"

func (c *gr53CaptureController) displayPassiveTarget() string {
	if c != nil && c.hasFrozenCfg && c.session != nil && c.frozenCfg.Mode == capture.ModePassive {
		return c.frozenCfg.TargetIPv4
	}
	if c == nil {
		return ""
	}
	return c.passiveTargetText
}

// displayPassiveInterfaceIndex returns the interface index the UI and the next
// start must use: the frozen one while a session is active, otherwise the
// draft selection.
func (c *gr53CaptureController) displayPassiveInterfaceIndex() int {
	if c != nil && c.hasFrozenCfg && c.session != nil && c.frozenCfg.Mode == capture.ModePassive {
		return c.frozenCfg.InterfaceIndex
	}
	if c == nil {
		return 0
	}
	return c.passiveIfaceIndex
}

func (c *gr53CaptureController) passiveInterfaceOption() int {
	index := c.displayPassiveInterfaceIndex()
	for i, iface := range c.passiveIfaces {
		if iface.Index == index {
			return i
		}
	}
	return 0
}

func (c *gr53CaptureController) selectedPassiveInterface() (capture.PassiveInterface, bool) {
	index := c.displayPassiveInterfaceIndex()
	for _, iface := range c.passiveIfaces {
		if iface.Index == index {
			return iface, true
		}
	}
	return capture.PassiveInterface{}, false
}

// passiveReady reports whether the passive draft has a selectable interface.
// Start stays disabled until then; buildConfig still re-validates everything.
func (c *gr53CaptureController) passiveReady() bool {
	_, ok := c.selectedPassiveInterface()
	return ok
}

// refreshPassiveInterfaces re-enumerates eligible interfaces and keeps the
// current selection when its index still exists. It is a draft-only action:
// a frozen session keeps the interface it opened.
func (c *gr53CaptureController) refreshPassiveInterfaces() {
	if c == nil || c.isFrozen() {
		return
	}
	list := capture.PassiveInterfaces()
	c.passiveIfaces = list
	previous := c.passiveIfaceIndex
	index := previous
	valid := false
	for _, iface := range list {
		if iface.Index == index {
			valid = true
			break
		}
	}
	if !valid {
		c.passiveIfaceIndex = 0
		if len(list) > 0 {
			c.passiveIfaceIndex = list[0].Index
		}
	}
	if c.passiveIfaceIndex != previous {
		c.startErr = nil
	}
}

// GR53CaptureSetPassiveInterface selects one enumerated interface by index.
// Selection is ignored while frozen and for indexes that are not listed.
func (a *App) GR53CaptureSetPassiveInterface(index int) {
	c := a.gr53Capture(true)
	if c == nil || c.isFrozen() || index <= 0 || index == c.passiveIfaceIndex {
		return
	}
	for _, iface := range c.passiveIfaces {
		if iface.Index == index {
			c.passiveIfaceIndex = index
			c.startErr = nil
			return
		}
	}
}

// GR53CaptureRefreshPassiveInterfaces re-scans the host for selectable
// interfaces. It never starts a session and never changes the frozen choice.
func (a *App) GR53CaptureRefreshPassiveInterfaces() {
	c := a.gr53Capture(true)
	if c == nil || c.destroyed || c.isFrozen() {
		return
	}
	c.refreshPassiveInterfaces()
}

// gr61RenderPassiveConfig draws the interface picker and the optional target
// filter. Egress, listen port and TUN scope are hidden in this mode.
func (a *App) gr61RenderPassiveConfig(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	frozen := ctrl.isFrozen()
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
	field(m.PassiveInterfaceLabel, func() {
		if len(ctrl.passiveIfaces) == 0 {
			ui.Text(c, m.PassiveInterfaceNone).FontSize(12).TextColor(p.Muted)
		} else {
			idx := ctrl.passiveInterfaceOption()
			entries := make([]uikit.TabEntry, 0, len(ctrl.passiveIfaces))
			for _, iface := range ctrl.passiveIfaces {
				label := iface.Name
				if len(iface.IPv4) > 0 {
					label += " · " + iface.IPv4[0]
				}
				entries = append(entries, uikit.TabEntry{Label: label, Disabled: frozen})
			}
			seg, changed := uikit.Segments(c, p, &idx, entries)
			seg.FillWidth()
			if changed && !frozen && idx >= 0 && idx < len(ctrl.passiveIfaces) {
				a.GR53CaptureSetPassiveInterface(ctrl.passiveIfaces[idx].Index)
			}
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if uikit.ActionCursor(ui.Button(c, m.PassiveRefresh).Disabled(frozen)).Clicked() {
				a.GR53CaptureRefreshPassiveInterfaces()
			}
			if iface, ok := ctrl.selectedPassiveInterface(); ok {
				ui.Text(c, fmt.Sprintf(m.PassiveInterfaceIPv4Fmt, strings.Join(iface.IPv4, ", "))).
					Font("monospace").FontSize(11).TextColor(p.Muted).Grow(1).MinWidth(0).
					SingleLine().Ellipsis("…").Tooltip(strings.Join(iface.IPv4, ", "))
			} else {
				ui.Text(c, m.PassiveInterfaceHint).FontSize(11).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			}
		})
	})
	field(m.PassiveTargetLabel, func() {
		input(&ctrl.passiveTargetText, ctrl.displayPassiveTarget(), m.PassiveTargetPlaceholder, m.PassiveTargetLabel)
		ui.Text(c, m.PassiveTargetHint).FontSize(11).TextColor(p.Muted)
	})
}
