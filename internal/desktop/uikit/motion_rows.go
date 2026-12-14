package uikit

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// RowRise is how far a list row rises into place as its group opens, in DIPs.
const RowRise float32 = 4

// RowTransition is the shared row entrance of the request tree and the capture
// packet list: a fade with a RowRise lift on the SpringExpand spring (§6.3).
// order is the row's position in its group for the StaggerStep stagger; callers
// bound it so a long list never delays its tail indefinitely. It is the same
// motion for both pages, so extract it here rather than in a page.
func RowTransition(order int) ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &ui.Animation{
			Spring: SpringExpand.Spring,
			Delay:  time.Duration(order) * StaggerStep,
		},
		Enter: &ui.Motion{Y: RowRise, Opacity: 0},
	}
}
