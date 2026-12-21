package desktop

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/desktop/uikit"
)

const (
	gr63SearchBarGap float32 = 8
	// Wide enough for the longest English/Chinese field label ("DNS Query",
	// "请求方法") plus Select padding and chevron without clipping.
	gr63SearchFieldSelectWidth float32 = 136
	// Below this available result-pane content width, count and Reset move to a
	// second row so the field selector and text input keep usable width.
	gr63SearchSingleRowMinWidth float32 = 600
	// Matches capture_ui.go: wide layout deducts the 304-DIP history sidebar,
	// 1-DIP hairline divider, and 16-DIP padding on both sides; narrow deducts
	// the 14-DIP scroll-column padding on both sides.
	gr63SearchWideChromeWidth     float32 = gr60CaptureHistorySidebarWidth + 1 + 32
	gr63SearchNarrowHorizontalPad float32 = 28
)

func gr63SearchContentWidth(winW float32, narrow bool) float32 {
	if narrow {
		return max(0, winW-gr63SearchNarrowHorizontalPad)
	}
	return max(0, winW-gr63SearchWideChromeWidth)
}

func gr63SearchBarStacksMeta(contentW float32, hasMeta bool) bool {
	return hasMeta && contentW < gr63SearchSingleRowMinWidth
}

// gr63RenderCaptureSearchBar renders the field selector, text query input,
// filtered match count, and Reset action. Wide panes stay single-row; compact
// panes move count and Reset to a second row when visible.
func (a *App) gr63RenderCaptureSearchBar(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow, filtering bool, matchedTotal int) {
	if ctrl == nil {
		return
	}
	sm := a.gr63SearchMsg()
	appFilter := ctrl.selectedAppFilter()
	fields := gr63SearchFieldsForApp(appFilter)
	field := gr63NormalizeSearchField(appFilter, ctrl.searchField)
	ctrl.searchField = field

	options := make([]string, len(fields))
	for i, f := range fields {
		options[i] = gr63SearchFieldLabel(sm, f)
	}
	selectedLabel := gr63SearchFieldLabel(sm, field)
	canReset := ctrl.canResetSearchFilters()
	hasMeta := filtering || canReset
	winW, _ := c.Size()
	stacked := gr63SearchBarStacksMeta(gr63SearchContentWidth(winW, narrow), hasMeta)

	renderSelect := func() {
		selectTip := gr63SearchFieldSelectTooltip(sm, appFilter, field)
		sel := uikit.ActionCursor(
			uikit.Select(c, &selectedLabel, options, nil).
				Width(gr63SearchFieldSelectWidth).
				Shrink(0).
				Label(sm.FieldSelectLabel).
				Tooltip(selectTip),
		)
		if sel.Changed() {
			if next, ok := gr63SearchFieldByLabel(sm, fields, selectedLabel); ok {
				ctrl.setSearchField(next)
				field = ctrl.selectedSearchField()
				canReset = ctrl.canResetSearchFilters()
				hasMeta = filtering || canReset
			}
		}
	}
	renderInput := func() {
		placeholder := gr63SearchFieldPlaceholder(sm, m, field)
		in := uikit.TextInput(c, &ctrl.filterText).Grow(1).MinWidth(0).
			Placeholder(placeholder).Label(placeholder)
		if tip := gr63SearchFieldTooltip(sm, field); tip != "" {
			in.Tooltip(tip)
		}
	}
	renderCount := func() {
		if filtering {
			ui.Text(c, fmt.Sprintf(m.FilteredSummaryFmt, matchedTotal)).
				FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
		}
	}
	renderReset := func() {
		if canReset {
			if uikit.ActionCursor(ui.Button(c, m.ClearFilter)).Clicked() {
				ctrl.resetCaptureFilters()
			}
		}
	}

	// Keep Column -> Row -> [Select, Input] fixed at every width and filter
	// state so MyGo never drops widget identity or TextInput focus when the
	// count/Reset controls appear, disappear, or move to a second row.
	ui.Column(c).Key("gr63-search-bar").FillWidth().Gap(gr63SearchBarGap).Children(func() {
		ui.Row(c).Key("gr63-search-primary").FillWidth().Gap(gr63SearchBarGap).AlignItems(ui.Center).Children(func() {
			renderSelect()
			renderInput()
			if !stacked {
				renderCount()
				renderReset()
			}
		})
		if stacked {
			ui.Row(c).Key("gr63-search-meta").FillWidth().Gap(gr63SearchBarGap).AlignItems(ui.Center).Children(func() {
				renderCount()
				ui.Box(c).Grow(1)
				renderReset()
			})
		}
	})
}
