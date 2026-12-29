package desktop

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
	"gorequest/internal/desktop/uikit"
	"gorequest/internal/runner"
	"gorequest/internal/suiteedit"
)

func (a *App) gr65SuiteOpenData(s *suiteEditorState) {
	m := a.suiteEditorMsg()
	s.err, s.notice, s.previewErr = "", "", ""
	if err := s.syncDatasetNumbers(); err != nil {
		s.err = err.Error()
		return
	}
	if a.ps == nil || s.draft.BeginDatasetEdit(a.ps.project) != nil {
		s.err = m.DataError
		return
	}
	s.dataRow, s.showSensitive = 0, false
	s.editSession++
}

func (s *suiteEditorState) gr65SuiteCancel() {
	discard := func() {
		s.renameRow, s.draft.PendingID = "", ""
		s.draft.DataEdit, s.showSensitive = nil, false
		s.err = ""
	}
	if s.draft.PendingID != "" || s.draft.DataEdit != nil && s.draft.DataEdit.Dirty() {
		s.confirmDiscard, s.pending = true, discard
		return
	}
	discard()
}

func (a *App) gr65SuiteApply(s *suiteEditorState, m suiteEditorMessages) {
	if a.ps == nil || a.ps.project == nil {
		s.err = m.InvalidDraft
		return
	}
	s.err = ""
	if s.renameRow != "" {
		switch s.draft.RenameStep(a.ps.project, s.renameRow, s.draft.PendingID) {
		case nil:
			s.renameRow = ""
		case suiteedit.ErrStepID:
			s.err = m.BadID
		case suiteedit.ErrSharedReference:
			s.err = m.SharedReference
		default:
			s.err = m.UnsafeRename
		}
		return
	}
	if err := s.draft.SaveDataset(a.ps.project); err != nil {
		s.err = m.DataError
		if core.IsConflict(err) {
			s.err = m.SaveConflict
		}
		return
	}
	s.showSensitive = false
	s.preview, s.previewErr = nil, ""
	s.notice = m.DataSaved
}

// Replace only the body of the existing modal. The suite's other controls
// cannot change the selected step or dataset while its editor is active.
func (a *App) gr65SuitePanel(c *ui.Context, t *ui.Theme, m suiteEditorMessages, p uikit.Palette, s *suiteEditorState) {
	d := s.draft
	action := m.ApplyID
	disabled := false
	if e := d.DataEdit; e != nil {
		action = m.SaveData
		ui.Text(c, d.Dataset.File).FillWidth().SingleLine().Tooltip(d.Dataset.File).TextColor(p.Text)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if uikit.ActionCursor(ui.Button(c, m.PrevRow).Disabled(s.dataRow == 0)).Clicked() {
				s.dataRow--
				s.showSensitive = false
			}
			ui.Text(c, fmt.Sprintf(m.DataRow, s.dataRow+1, e.Rows())).FontSize(12).TextColor(p.Text)
			if uikit.ActionCursor(ui.Button(c, m.NextRow).Disabled(s.dataRow+1 >= e.Rows())).Clicked() {
				s.dataRow++
				s.showSensitive = false
			}
		})
		ui.Scroll(c).Key(fmt.Sprintf("suite-data-%d-%d", s.editSession, s.dataRow)).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Text(c, m.DataHint).FillWidth().FontSize(12).TextColor(p.Muted)
				reveal := m.Reveal
				if s.showSensitive {
					reveal = m.Hide
				}
				if uikit.ActionCursor(ui.Button(c, reveal)).Clicked() {
					s.showSensitive = !s.showSensitive
				}
				for i := 0; i < e.Columns(); i++ {
					field, kind, value := e.Cell(s.dataRow, i)
					ui.Column(c).Key(i).FillWidth().Gap(4).Children(func() {
						ui.Text(c, field+" · "+kind).FontSize(12).TextColor(p.Text).FillWidth().SingleLine()
						switch {
						case runner.IsSensitiveField(field) && !s.showSensitive:
							ui.Text(c, "***").TextColor(p.Muted)
						case kind == "null":
							ui.Text(c, "null").TextColor(p.Muted)
						default:
							ui.TextArea(c, value).Label(fmt.Sprintf(m.EditField, field)).FillWidth().Height(84).Changed()
						}
					})
				}
			})
		})
		disabled = !e.Dirty()
	} else {
		ui.Column(c).Key(fmt.Sprintf("suite-rename-%d", s.editSession)).FillWidth().Grow(1).Gap(10).Children(func() {
			if idx := d.StepIndex(s.renameRow); idx >= 0 {
				ui.Text(c, m.Rename+" · "+d.Steps[idx].ID).SingleLine().FillWidth().TextColor(p.Text)
			}
			ui.Text(c, m.RenameHint).FillWidth().FontSize(12).TextColor(p.Muted)
			ui.TextInput(c, &d.PendingID).FillWidth().Label(m.ProposedID).Placeholder(m.ProposedID).Changed()
		})
	}
	if s.err != "" {
		ui.Text(c, s.err).FillWidth().FontSize(12).TextColor(t.Danger)
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if uikit.ActionCursor(ui.Button(c, m.Cancel)).Clicked() {
			s.gr65SuiteCancel()
		}
		ui.Box(c).Grow(1)
		if uikit.ActionCursor(uikit.PrimaryButton(c, action).Disabled(disabled)).Clicked() {
			a.gr65SuiteApply(s, m)
		}
	})
}
