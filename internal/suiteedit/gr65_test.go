package suiteedit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorequest/internal/core"
	"gorequest/internal/runner"
)

const gr65Path = "suites/edit.suite.yaml"

func gr65Source(t *testing.T, extra string) (*core.Project, *Draft, *core.RequestEntry) {
	t.Helper()
	p := newTestProject(t)
	r := addRequest(t, p, "", "One", "http://127.0.0.1/")
	writeSuite(t, p, gr65Path, strings.ReplaceAll(`schemaVersion: 1
id: edit
variables:
  link: '{{ steps.a.out }}'
steps:
  - id: 'a' # keep {{steps.a.out}}
    request: REQUEST
    extract:
      - {name: out, from: header, header: X-Result}
    retry: {maxAttempts: 2}
`+extra, "REQUEST", r.Request.ID))
	d, err := Load(p, gr65Path)
	if err != nil {
		t.Fatal(err)
	}
	return p, d, r
}

func TestGR65RenameVariableDeleteGuard(t *testing.T) {
	p, d, _ := gr65Source(t, "")
	row := d.Steps[0].RowID
	if err := d.RenameStep(p, row, "next"); err != nil {
		t.Fatal(err)
	}
	if d.Variables["link"] != "{{ steps.next.out }}" || d.CanDeleteStep(p, row) == nil {
		t.Fatal("unprotected variable")
	}
	delete(d.Variables, "link")
	if err := d.CanDeleteStep(p, row); err != nil {
		t.Fatal(err)
	}
}

func TestGR65RenameRoundTrip(t *testing.T) {
	p, d, _ := gr65Source(t, `  - id: a2
    request: REQUEST
    extract: [{name: out, from: header, header: X-Other}]
  - id: last
    request: REQUEST
    needs: ['a', a2] # keep deps
    before:
      - set: {name: copied, value: '{{steps.a.out}}:{{steps.a2.out}}'}
    assert:
      - body: {contains: 'x{{steps.a.out}}y{{ steps.a.out }}'}
after:
  - set: {name: done, value: '{{steps.a.out}}'}
`)
	st := d.Steps[0]
	sig := d.Signature()
	for _, id := range []string{"", "a2", "a.b", "9bad", "bad id", " a", "new/step"} {
		if d.RenameStep(p, st.RowID, id) != ErrStepID || sig != d.Signature() {
			t.Fatalf("accepted or mutated on %q", id)
		}
	}
	d.MoveStep(0, 1)
	for _, id := range []string{"middle", "new_id-2"} {
		if err := d.RenameStep(p, st.RowID, id); err != nil {
			t.Fatal(err)
		}
		if d.Steps[1] != st || st.ID != id || d.Steps[2].Needs[0] != id || d.Steps[2].Needs[1] != "a2" {
			t.Fatal("identity or dependency mismatch")
		}
	}
	if _, digest, err := p.Store.Read(gr65Path); err != nil || digest != d.Baseline {
		t.Fatal("rename wrote before save")
	}
	if _, _, err := Save(p, d); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(p, gr65Path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Steps[1].Retry == nil || reloaded.Steps[1].ID != "new_id-2" || reloaded.Steps[2].Needs[0] != "new_id-2" ||
		reloaded.After[0].Set.Value != "{{steps.new_id-2.out}}" || reloaded.Steps[2].Before[0].Set.Value != "{{steps.new_id-2.out}}:{{steps.a2.out}}" {
		t.Fatal("wrong saved node or references")
	}
	for _, want := range []string{"# keep {{steps.a.out}}", "# keep deps", "'new_id-2'", "x{{steps.new_id-2.out}}y{{ steps.new_id-2.out }}"} {
		if !strings.Contains(string(reloaded.Source), want) {
			t.Fatalf("lost %s", want)
		}
	}
	if err := d.RenameStep(p, st.RowID, "again"); err != nil {
		t.Fatal(err)
	}
	writeSuite(t, p, gr65Path, "# external\n")
	if _, _, err := Save(p, d); !core.IsConflict(err) || st.ID != "again" {
		t.Fatal("lost conflict or draft")
	}
	if got, _, err := p.Store.Read(gr65Path); err != nil || string(got) != "# external\n" {
		t.Fatal("overwrote external edit")
	}
}

func TestGR65UnsafeRename(t *testing.T) {
	for _, extra := range []string{
		"    name: '{{steps.a.out}}'\n",
		"    after: [{set: {name: v, value: '{{steps.a.out'}}]\n",
		"    after: [{set: {name: v, value: '{{steps.a.unknown}}'}}]\n",
		"    after: [{set: {name: v, value: '{{steps.b.out}}'}}]\n",
	} {
		p, d, _ := gr65Source(t, extra)
		sig := d.Signature()
		if err := d.RenameStep(p, d.Steps[0].RowID, "b"); err == nil || d.Signature() != sig {
			t.Fatal("unsafe migration")
		}
	}
	p, d, r := gr65Source(t, "")
	st := d.Steps[0]
	st.ID = "b"
	if _, _, err := Save(p, d); err == nil {
		t.Fatal("direct ID mutation saved")
	}
	st.ID = "a"
	r.Request.HTTP.URL += "?v={{steps.a.out}}"
	if err := d.RenameStep(p, st.RowID, "b"); err != ErrSharedReference || st.ID != "a" {
		t.Fatal("shared reference accepted")
	}
	r.Request.HTTP.URL = "http://127.0.0.1/"
	if err := d.RenameStep(p, st.RowID, "b"); err != nil {
		t.Fatal(err)
	}
	writeSuite(t, p, r.RelPath, "# changed\n")
	if _, _, err := Save(p, d); err != ErrSharedReference {
		t.Fatal("stale request accepted")
	}
}

func gr65Data(t *testing.T, format, src string) (*core.Project, *Draft) {
	t.Helper()
	p := newTestProject(t)
	d := NewDraft("data", "data")
	d.Dataset = DatasetDraft{Enabled: true, Format: format, File: "data." + format}
	writeSuite(t, p, d.Dataset.File, src)
	return p, d
}

func TestGR65CSVEditBeyondPreview(t *testing.T) {
	const head = "\xef\xbb\xbfuser;token\r\n"
	const last = "\"line\r\ntwo\";untouched"
	prefix := head + strings.Repeat("\"a;b\";fixture\r\n", 21)
	p, d := gr65Data(t, "csv", prefix+last)
	d.Dataset.Delimiter = ";"
	pv, err := PreviewDataset(p, d, 0, 0)
	if err != nil || !pv.RowsTruncated || pv.Rows[0]["token"] != "***" {
		t.Fatal("expected a masked prefix")
	}
	if err := d.BeginDatasetEdit(p); err != nil {
		t.Fatal(err)
	}
	e := d.DataEdit
	if e.Rows() != 22 || e.Columns() != 2 {
		t.Fatal("truncated edit")
	}
	if _, _, v := e.Cell(22, 0); v != nil {
		t.Fatal("out-of-range cell")
	}
	_, _, v := e.Cell(21, 0)
	if *v != "line\ntwo" {
		t.Fatal("multiline cell")
	}
	*v = "x;\"y\"\nz"
	if !e.Dirty() || strings.Contains(d.Signature(), "fixture") {
		t.Fatal("dirty state leaked values")
	}
	if err := d.SaveDataset(p); err != nil {
		t.Fatal(err)
	}
	got, _, err := p.Store.Read(d.Dataset.File)
	if err != nil || string(got) != prefix+"\"x;\"\"y\"\"\r\nz\";untouched" || d.DataEdit != nil {
		t.Fatal("CSV formatting, quoting or untouched bytes changed")
	}
	if err := runner.ValidateDataset(p, d.Dataset.Spec()); err != nil {
		t.Fatal(err)
	}
}

func TestGR65JSONEditTypes(t *testing.T) {
	const src = `[ { "n": 9007199254740993, "b":true, "s":"0001","nil":null } ]`
	p, d := gr65Data(t, "json", src)
	if err := d.BeginDatasetEdit(p); err != nil {
		t.Fatal(err)
	}
	e := d.DataEdit
	_, _, b := e.Cell(0, 1)
	*b = "1"
	if err := d.SaveDataset(p); err == nil || d.DataEdit != e {
		t.Fatal("changed boolean type")
	}
	*b = "false"
	_, _, s := e.Cell(0, 2)
	*s = "002"
	if err := d.SaveDataset(p); err != nil {
		t.Fatal(err)
	}
	got, _, err := p.Store.Read(d.Dataset.File)
	if err != nil || string(got) != strings.NewReplacer("true", "false", "0001", "002").Replace(src) {
		t.Fatal("lost precision, type or formatting")
	}
}

func TestGR65DatasetRejectsUnsafeInput(t *testing.T) {
	for _, raw := range []string{`[{"a":1,"a":2}]`, `[{"a":1}] junk`, `[{"a":[]}]`, `[{"a":1},{"b":2}]`, `[]`} {
		p, d := gr65Data(t, "json", raw)
		if d.BeginDatasetEdit(p) == nil || d.DataEdit != nil {
			t.Fatal("accepted invalid JSON dataset")
		}
	}
	p, d := gr65Data(t, "csv", "x\n1\n2\n")
	for _, path := range []string{"../data.csv", "/data.csv", "C:/data.csv", "missing.csv", "project.yaml"} {
		d.Dataset.File = path
		if d.BeginDatasetEdit(p) == nil {
			t.Fatal("unsafe path")
		}
	}
	d.Dataset.File = "data.csv"
	d.Dataset.MaxRows = 1
	if d.BeginDatasetEdit(p) == nil {
		t.Fatal("row cap")
	}
	d.Dataset.MaxRows = 0
	writeSuite(t, p, d.Dataset.File, "x\n"+strings.Repeat("x", int(runner.DefaultPreviewBytes)))
	if d.BeginDatasetEdit(p) == nil {
		t.Fatal("oversized prefix accepted")
	}
	outside := filepath.Join(t.TempDir(), "other.csv")
	if err := os.WriteFile(outside, []byte("x\n1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(p.Dir, "link.csv")); err != nil {
		t.Fatal(err)
	}
	d.Dataset.File = "link.csv"
	if d.BeginDatasetEdit(p) == nil {
		t.Fatal("symlink escape")
	}
}

func TestGR65DatasetSaveFailure(t *testing.T) {
	const src = "token\n12\n"
	p, d := gr65Data(t, "csv", src)
	d.Dataset.MaxBytes = int64(len(src))
	d.Dataset.Types = map[string]string{"token": "number"}
	if err := d.BeginDatasetEdit(p); err != nil {
		t.Fatal(err)
	}
	e := d.DataEdit
	_, _, v := e.Cell(0, 0)
	for _, x := range []string{"xx", "123"} {
		*v = x
		if err := d.SaveDataset(p); err != ErrDatasetEdit || d.DataEdit != e || *v != x {
			t.Fatal("lost draft or saved invalid cell")
		}
	}
	if got, _, err := p.Store.Read(d.Dataset.File); err != nil || string(got) != src {
		t.Fatal("validation failure wrote data")
	}
	*v = "34"
	d.Dataset.File = "other.csv"
	if d.SaveDataset(p) == nil || p.Store.Exists("other.csv") {
		t.Fatal("retargeted save")
	}
	d.Dataset.File = "data.csv"
	writeSuite(t, p, d.Dataset.File, "token\n56\n")
	if err := d.SaveDataset(p); !core.IsConflict(err) || !e.Dirty() {
		t.Fatal("conflict not retained")
	}
	if got, digest, err := p.Store.Read(d.Dataset.File); err != nil || string(got) != "token\n56\n" {
		t.Fatal("external file overwritten")
	} else if err := p.Store.RemoveChecked(d.Dataset.File, digest); err != nil {
		t.Fatal(err)
	}
	if err := d.SaveDataset(p); !core.IsConflict(err) || p.Store.Exists(d.Dataset.File) {
		t.Fatal("deleted file recreated")
	}
}
