package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/sdkgen"
)

func TestSDKLanguageSwitchAndPythonApply(t *testing.T) {
	a, ps := openTestProject(t, "SDKDemo")
	sdkTestRequest(t, ps)

	a.OpenSDKModal()
	st := a.SDK()
	st.TargetDir = filepath.Join(t.TempDir(), "py-sdk")

	a.RefreshSDKPreview()
	waitSDKPreview(t, st)
	if st.Err != "" {
		t.Fatalf("Go preview failed: %s", st.Err)
	}
	if st.Plan.Result.Language != string(sdkgen.LanguageGo) {
		t.Fatalf("language = %q", st.Plan.Result.Language)
	}

	st.LanguageIdx = 2
	a.invalidateSDKPreview(st)
	if st.Plan != nil {
		t.Fatal("switching to Python must invalidate the prior preview")
	}
	if st.Err != a.sdkMsg().NeedPreview {
		t.Fatalf("expected NeedPreview error, got %q", st.Err)
	}

	a.RefreshSDKPreview()
	waitSDKPreview(t, st)
	if st.Err != "" {
		t.Fatalf("Python preview failed: %s", st.Err)
	}
	if st.Plan.Result.Language != string(sdkgen.LanguagePython) {
		t.Fatalf("language = %q, want python", st.Plan.Result.Language)
	}
	if st.Plan.Result.TemplateVersion != sdkgen.TemplateVersionPython {
		t.Fatalf("templateVersion = %q, want %q", st.Plan.Result.TemplateVersion, sdkgen.TemplateVersionPython)
	}
	if st.Plan.Result.GeneratorVersion != sdkgen.GeneratorVersion {
		t.Fatalf("generatorVersion = %q, want %q", st.Plan.Result.GeneratorVersion, sdkgen.GeneratorVersion)
	}

	a.ApplySDK()
	if st.Err != "" {
		t.Fatalf("Python apply failed: %s", st.Err)
	}
	pkg := st.PackageName
	for _, rel := range []string{
		pkg + "/__init__.py",
		pkg + "/client.py",
		pkg + "/errors.py",
		pkg + "/models.py",
		pkg + "/operations.py",
		"pyproject.toml",
		"verify.py",
		"README.md",
		sdkgen.ManifestName,
	} {
		if _, err := os.Stat(filepath.Join(st.TargetDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected %s on disk: %v", rel, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(st.TargetDir, sdkgen.ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(raw)
	if !strings.Contains(manifest, `"language": "python"`) || !strings.Contains(manifest, `"templateVersion": "py/1"`) {
		t.Fatalf("manifest missing python language/template:\n%s", manifest)
	}

	// Re-previewing the written Python SDK produces all unchanged actions.
	a.RefreshSDKPreview()
	waitSDKPreview(t, st)
	if st.Err != "" {
		t.Fatalf("repeat Python preview failed: %s", st.Err)
	}
	for _, action := range st.Plan.Actions {
		if action.Kind != sdkgen.ActionUnchanged {
			t.Fatalf("expected unchanged action, got %+v", action)
		}
	}
}

func TestSDKPythonCrossLanguageTargetRejected(t *testing.T) {
	a, ps := openTestProject(t, "SDKDemo")
	sdkTestRequest(t, ps)

	a.OpenSDKModal()
	st := a.SDK()
	st.TargetDir = filepath.Join(t.TempDir(), "py-sdk")
	st.LanguageIdx = 2
	a.RefreshSDKPreview()
	waitSDKPreview(t, st)
	if st.Err != "" {
		t.Fatalf("Python preview failed: %s", st.Err)
	}
	a.ApplySDK()
	if st.Err != "" {
		t.Fatalf("Python apply failed: %s", st.Err)
	}

	for _, tc := range []struct {
		name string
		idx  int
	}{
		{"go", 0},
		{"typescript", 1},
	} {
		st.LanguageIdx = tc.idx
		st.Plan = nil
		a.RefreshSDKPreview()
		waitSDKPreview(t, st)
		if st.Err == "" || !strings.Contains(st.Err, "already contains a python SDK") {
			t.Fatalf("%s into python dir: expected conflict, got %q", tc.name, st.Err)
		}
		if st.Plan != nil {
			t.Fatalf("%s into python dir: conflict must not leave a plan", tc.name)
		}
	}
}

func TestSDKModalRendersAndSelectsPythonControls(t *testing.T) {
	a, ps := openTestProject(t, "SDKDemo")
	sdkTestRequest(t, ps)
	a.OpenSDKModal()
	st := a.SDK()
	st.TargetDir = filepath.Join(t.TempDir(), "py-sdk")
	a.RefreshSDKPreview()
	waitSDKPreview(t, st)
	if st.Err != "" {
		t.Fatalf("preview failed: %s", st.Err)
	}

	if sdkEN.LanguagePython == "" || sdkEN.PythonNote == "" || sdkZH.LanguagePython == "" || sdkZH.PythonNote == "" {
		t.Fatal("Python SDK i18n labels/notes must be populated for both English and Chinese")
	}

	tt := ui.NewTester(a.SDKView, 1200, 820)
	tt.Frame()
	if _, ok := tt.Find(a.sdkMsg().LanguagePython); !ok {
		t.Fatalf("Python language control not rendered; texts=%v", tt.Texts())
	}
	tt.Click(a.sdkMsg().LanguagePython)
	tt.Frame()
	if st.LanguageIdx != 2 {
		t.Fatalf("clicking Python segment set LanguageIdx=%d, want 2", st.LanguageIdx)
	}
	if st.Plan != nil {
		t.Fatal("clicking Python segment must clear the previous Go preview")
	}
	if st.Err != a.sdkMsg().NeedPreview {
		t.Fatalf("expected NeedPreview after clicking Python segment, got %q", st.Err)
	}
	if _, ok := tt.Find(a.sdkMsg().PythonNote); !ok {
		t.Fatalf("Python runtime note not rendered; texts=%v", tt.Texts())
	}
}
