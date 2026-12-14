package desktop

import (
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
)

// GR62-I UX15: after a successful cURL import the modal offers "View request",
// which closes it and focuses the imported tab instead of the old request.
func TestGR62IImportViewRequestFocusesImportedTab(t *testing.T) {
	a, ps := openTestProject(t, "GR62I View Request")
	a.OpenImportCURLModal()
	st := a.Interop()
	st.CURLInput = `curl -X POST 'https://api.example.com/v1/orders?source=ios' -d '{"名称":"苹果"}'`

	a.StageImportPreview()
	if st.ImportErr != "" || st.StagedPlan == nil {
		t.Fatalf("stage preview: err=%q plan=%v", st.ImportErr, st.StagedPlan)
	}
	a.ConfirmAndApplyImport()
	if st.ImportErr != "" {
		t.Fatalf("apply import: %s", st.ImportErr)
	}
	if len(st.LastImportedIDs) != 1 {
		t.Fatalf("last imported ids = %v", st.LastImportedIDs)
	}
	id := st.LastImportedIDs[0]
	active := ps.activeTab()
	if active == nil || active.Entry == nil || active.Entry.Request == nil || active.Entry.Request.ID != id {
		t.Fatalf("confirm must open the imported request, active=%+v", active)
	}

	tt := ui.NewTester(a.InteropView, 1280, 860)
	tt.Frame()
	if !tt.HasText("View request") {
		t.Fatalf("success must offer View request; texts=%v", tt.Texts())
	}
	if err := tt.Click("View request"); err != nil {
		t.Fatalf("click View request: %v", err)
	}
	tt.Frame()
	if st.ImportOpen {
		t.Fatal("View request must close the import modal")
	}
	active = ps.activeTab()
	if active == nil || active.Entry == nil || active.Entry.Request == nil || active.Entry.Request.ID != id {
		t.Fatalf("View request must focus the imported tab, active=%+v", active)
	}
}

// GR62-I UX15: a plan invalidated by edited input can never be confirmed.
func TestGR62IStalePreviewCannotBeApplied(t *testing.T) {
	a, _ := openTestProject(t, "GR62I Stale Preview")
	a.OpenImportCURLModal()
	st := a.Interop()
	st.CURLInput = `curl 'https://api.example.com/orders?source=ios'`
	a.StageImportPreview()
	if st.StagedPlan == nil {
		t.Fatal("expected a staged plan")
	}

	a.gr62iInvalidateStagedPreview()
	if st.StagedPlan != nil || !st.PreviewStale {
		t.Fatalf("invalidation must drop the plan and flag staleness (plan=%v stale=%v)", st.StagedPlan, st.PreviewStale)
	}
	tt := ui.NewTester(a.InteropView, 1280, 860)
	tt.Frame()
	if !tt.HasText(gr62iEN.PreviewStale) {
		t.Fatalf("stale notice missing; texts=%v", tt.Texts())
	}

	a.ConfirmAndApplyImport()
	if !strings.Contains(st.ImportErr, "Generate a preview before applying") {
		t.Fatalf("confirm must be refused after invalidation, err=%q", st.ImportErr)
	}
}

// GR62-I: only requests actually created or updated may be targeted by the
// success action; skipped/conflicted mappings are ignored.
func TestGR62IAppliedRequestIDsSkipAndRename(t *testing.T) {
	skip := core.ImportPreview{Format: core.FormatCURL, IDMappings: []core.IDMapping{
		{EntityKind: "request", SourceID: "req-post-orders", TargetID: "req-post-orders", Action: "skip"},
	}}
	if got := gr62iAppliedRequestIDs(skip, []string{"req-post-orders"}); len(got) != 0 {
		t.Fatalf("skipped mapping must not be opened, got %v", got)
	}
	rename := core.ImportPreview{Format: core.FormatCURL, IDMappings: []core.IDMapping{
		{EntityKind: "request", SourceID: "req-post-orders", TargetID: "req-post-orders-copy", Action: "rename"},
	}}
	if got := gr62iAppliedRequestIDs(rename, []string{"req-post-orders-copy"}); len(got) != 1 || got[0] != "req-post-orders-copy" {
		t.Fatalf("renamed mapping = %v", got)
	}
	noMapping := core.ImportPreview{Format: core.FormatPostmanCollection}
	if got := gr62iAppliedRequestIDs(noMapping, []string{"req-a", ""}); len(got) != 1 || got[0] != "req-a" {
		t.Fatalf("importers without request mappings keep their ids, got %v", got)
	}
}

// GR62-I UX15: the summary leads with query/header/body facts in Chinese, the
// file details collapse behind a toggle, and a real conflict stays visible.
func TestGR62ICURLSummaryRendersAndConflictStaysVisible(t *testing.T) {
	a, _ := openChineseTestProject(t, "GR62I 中文摘要")
	a.OpenImportCURLModal()
	st := a.Interop()
	st.CURLInput = `curl -X POST 'https://api.example.com/orders?source=ios' -H 'Content-Type: application/json' -d '{"名称":"苹果"}'`
	a.StageImportPreview()
	if st.ImportErr != "" || st.StagedPlan == nil {
		t.Fatalf("stage preview: err=%q", st.ImportErr)
	}

	tt := ui.NewTester(a.InteropView, 1280, 860)
	tt.Frame()
	for _, want := range []string{"导入摘要", "查询（1）", "source=ios", "Content-Type", "字段：", "名称"} {
		if !tt.HasText(want) {
			t.Fatalf("summary missing %q; texts=%v", want, tt.Texts())
		}
	}
	assertNoText(t, tt, "苹果")
	if !tt.HasText("待写入文件变更") {
		t.Fatalf("detailed changes should stay visible by default; texts=%v", tt.Texts())
	}
	if err := tt.Click("收起文件与 ID 明细"); err != nil {
		t.Fatalf("collapse details: %v", err)
	}
	tt.Frame()
	if tt.HasText("待写入文件变更") {
		t.Fatal("collapsed details still render file changes")
	}
	if !tt.HasText("（已收起）") {
		t.Fatalf("collapsed summary line missing; texts=%v", tt.Texts())
	}

	if err := tt.Click("确认并应用导入"); err != nil {
		t.Fatalf("apply import: %v", err)
	}
	tt.Frame()

	// Re-previewing the same target with the fail policy must keep the summary
	// and show the blocking conflict before any confirm can run.
	st.ConflictPolicyIdx = 0
	a.StageImportPreview()
	if st.StagedPlan == nil || st.StagedPlan.Preview().CanApply {
		t.Fatalf("expected a blocked re-preview, plan=%v", st.StagedPlan)
	}
	tt.Frame()
	for _, want := range []string{"阻塞冲突", "导入摘要", "source=ios"} {
		if !tt.HasText(want) {
			t.Fatalf("blocked preview missing %q; texts=%v", want, tt.Texts())
		}
	}
}

// GR62-I: undo clears the "view request" target along with the stale plan.
func TestGR62IRollbackClearsViewTarget(t *testing.T) {
	a, _ := openTestProject(t, "GR62I Rollback")
	a.OpenImportCURLModal()
	st := a.Interop()
	st.CURLInput = `curl 'https://api.example.com/orders'`
	a.StageImportPreview()
	a.ConfirmAndApplyImport()
	if st.ImportErr != "" || len(st.LastImportedIDs) == 0 {
		t.Fatalf("apply: err=%q ids=%v", st.ImportErr, st.LastImportedIDs)
	}
	a.RollbackLastImport()
	if st.ImportErr != "" {
		t.Fatalf("rollback: %s", st.ImportErr)
	}
	if st.LastReceipt != nil || len(st.LastImportedIDs) != 0 || st.StagedPlan != nil || st.PreviewStale {
		t.Fatalf("rollback left stale view state: receipt=%v ids=%v plan=%v stale=%v",
			st.LastReceipt, st.LastImportedIDs, st.StagedPlan, st.PreviewStale)
	}
	tt := ui.NewTester(a.InteropView, 1280, 860)
	tt.Frame()
	if tt.HasText("View request") {
		t.Fatal("View request must disappear after rollback")
	}
}

// GR62-I keeps both catalogs complete so a hot language switch cannot render a
// blank label.
func TestGR62IMessagesCoverEveryField(t *testing.T) {
	typ := reflect.TypeOf(gr62iMessages{})
	zh := reflect.ValueOf(gr62iZH)
	en := reflect.ValueOf(gr62iEN)
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type.Kind() != reflect.String {
			continue
		}
		if strings.TrimSpace(zh.Field(i).String()) == "" {
			t.Errorf("gr62iZH.%s is empty", f.Name)
		}
		if strings.TrimSpace(en.Field(i).String()) == "" {
			t.Errorf("gr62iEN.%s is empty", f.Name)
		}
	}
}
