package desktop

import (
	"github.com/egoist/mygo/ui"

	"gorequest/internal/desktop/uikit"
)

// GR61 detail copy affordance: one small copy icon beside the value or section
// heading it acts on. The accessible name and the tooltip carry the action and
// its subject (for example "Copy Src" or "Copy X-Demo"), so a column of
// otherwise identical icons stays distinguishable. Callers keep the actual copy
// through gr60CopyCaptureText and the existing formatters; none of them derive
// the copied text from an ellipsized label.

// gr61CopyIconButtonSize is the hit target in DIPs (24–28 per the design): the
// icon is 14, so the box stays comfortable without taking over a dense row.
const gr61CopyIconButtonSize float32 = 26

// gr61CopyIconButton renders a compact copy button with the accessible name and
// tooltip label. Disable it before ActionCursor, since MyGo keeps an explicit
// cursor on a disabled element. The returned bool reports a click this frame;
// callers build expensive copied text only when it is true.
func gr61CopyIconButton(c *ui.Context, p uikit.Palette, label string, disabled bool) (ui.Element, bool) {
	b := ui.ButtonBase(c).Size(gr61CopyIconButtonSize, gr61CopyIconButtonSize).Radius(5).Center().Shrink(0)
	b.Disabled(disabled)
	b = uikit.ActionCursor(b)
	bg := ui.Transparent
	fg := p.Muted
	switch {
	case disabled:
		fg = p.Faint
	case b.Pressed():
		bg = p.Press
		fg = p.Text
	case b.Hovered() || b.Focused():
		bg = p.Hover
		fg = p.Text
	}
	b.Background(b.AnimateColor("gr61-copy-bg", bg, uikit.AnimHover))
	b.Children(func() {
		ui.Icon(c, uikit.IconCopy).FontSize(14).TextColor(fg)
	})
	if label != "" {
		b.Label(label)
		b.Tooltip(label)
	}
	return b, b.Clicked()
}
