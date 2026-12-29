package desktop

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/suiteedit"
)

func TestGR65SuiteEditorActions(t *testing.T) {
	a, ps := openTestProject(t, "Suite editing")
	req := suiteEditorRequest(t, ps, "One", "http://127.0.0.1/")
	const rel = "suites/edit.suite.yaml"
	const csv = "user,token\r\n,hidden-fixture\r\ntwo,other\r\n"
	suiteEditorWrite(t, ps, "data.csv", csv)
	src := fmt.Sprintf("schemaVersion: 1\nid: edit\ndataset: {format: csv, file: data.csv}\nsteps:\n  - id: old\n    request: %s\n  - id: second\n    request: %s\n    needs: [old]\n", req.Request.ID, req.Request.ID)
	suiteEditorWrite(t, ps, rel, src)
	m := a.suiteEditorMsg()
	a.OpenRunner()
	tt := ui.NewTester(func(c *ui.Context) { a.RunnerModals(c, c.Theme()) }, 1200, 900)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click(m.OpenEntry)
	s := a.suiteEditorState(false)
	if s == nil || !s.open || s.draft == nil {
		t.Fatal("Runner did not open the suite")
	}
	click(m.Rename)
	click(m.ProposedID)
	tt.Type("updated")
	tt.Frame()
	if !ps.hasDirty() || s.draft.Steps[0].ID != "old" {
		t.Fatal("pending ID committed early or missing quit protection")
	}
	click(m.ApplyID)
	if s.err != "" || s.draft.Steps[1].Needs[0] != "updated" {
		t.Fatalf("apply: %s", s.err)
	}
	tt.Scroll(780, 510, 0, 1200)
	tt.Frame()
	click(m.EditData)
	tt.SetSize(540, 600)
	tt.Frame()
	if s.draft.DataEdit == nil || tt.HasText("hidden-fixture") || !tt.HasText("***") {
		t.Fatal("missing editor or unmasked value")
	}
	click(m.NextRow)
	if s.dataRow != 1 {
		t.Fatal("next row unreachable")
	}
	click(m.PrevRow)
	click(fmt.Sprintf(m.EditField, "user"))
	tt.Type("alice")
	tt.Frame()
	if !s.draft.DataEdit.Dirty() {
		t.Fatal("text did not reach data editor")
	}
	if err := a.saveAllDirty(); err == nil || !s.dirty() {
		t.Fatal("Save All bypassed separate save")
	}
	click(m.Cancel)
	click(m.KeepEditing)
	click(m.SaveData)
	if s.err != "" || s.draft.DataEdit != nil || !s.dirty() {
		t.Fatalf("data save: %s", s.err)
	}
	if data, _, err := ps.project.Store.Read("data.csv"); err != nil || string(data) != strings.Replace(csv, ",hidden", "alice,hidden", 1) {
		t.Fatal("wrong data saved")
	}
	if data, _, err := ps.project.Store.Read(rel); err != nil || string(data) != src {
		t.Fatal("data save also wrote the suite")
	}
	click(m.Save)
	d, err := suiteedit.Load(ps.project, rel)
	if err != nil || s.dirty() || d.Steps[0].ID != "updated" || d.Steps[1].Needs[0] != "updated" {
		t.Fatal("suite save failed")
	}
}

func TestGR65SuiteDataConflictAndDiscard(t *testing.T) {
	a, ps := openTestProject(t, "Data edit")
	req := suiteEditorRequest(t, ps, "One", "http://127.0.0.1/")
	suiteEditorWrite(t, ps, "suites/edit.suite.yaml", "schemaVersion: 1\nid: edit\ndataset: {format: json, file: data.json}\nsteps:\n  - id: first\n    request: "+req.Request.ID+"\n")
	suiteEditorWrite(t, ps, "data.json", `[{"name":"one"}]`)
	a.OpenSuiteEditor()
	s := a.suiteEditorState(false)
	a.gr65SuiteOpenData(s)
	if s.draft.DataEdit == nil || s.dirty() {
		t.Fatal("opening created an edit")
	}
	_, _, v := s.draft.DataEdit.Cell(0, 0)
	*v = "mine"
	if !ps.hasDirty() {
		t.Fatal("data-only edit unguarded")
	}
	h := &installerHandoff{}
	h.approveWindow(a)
	*v = "changed"
	if h.isApproved(a) {
		t.Fatal("stale discard approval")
	}
	const external = `[{"name":"external"}]`
	suiteEditorWrite(t, ps, "data.json", external)
	m := a.suiteEditorMsg()
	a.gr65SuiteApply(s, m)
	if s.err != m.SaveConflict || !s.dirty() || *v != "changed" {
		t.Fatal("conflict lost the draft")
	}
	s.gr65SuiteCancel()
	if !s.confirmDiscard {
		t.Fatal("no confirmation")
	}
	a.DiscardSuiteEditorDraft()
	if s.dirty() || !s.open || s.draft.DataEdit != nil {
		t.Fatal("discard did not return to the saved suite")
	}
	if raw, _, err := ps.project.Store.Read("data.json"); err != nil || string(raw) != external {
		t.Fatal("external data overwritten")
	}
}
