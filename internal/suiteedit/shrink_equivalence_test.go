package suiteedit

// Equivalence pins for the GR52-S shrink: the needs comparison and the
// trailing-newline rule are behaviour-identical to the helpers they replaced.

import (
	"bytes"
	"testing"

	"gopkg.in/yaml.v3"
)

const shrinkSuiteSource = `schemaVersion: 1
id: demo
name: Demo
steps:
  - id: login
    request: collections/auth/login.request.yaml
    needs: []
`

func shrinkDraft() *Draft {
	return &Draft{
		SchemaVersion: 1,
		ID:            "demo",
		Name:          "Demo",
		Steps: []*StepDraft{{
			RowID:      "row-1",
			ID:         "login",
			RequestRef: "collections/auth/login.request.yaml",
		}},
	}
}

func patchedStep(t *testing.T, d *Draft) map[string]any {
	t.Helper()
	out, err := PatchSuite([]byte(shrinkSuiteSource), d)
	if err != nil {
		t.Fatalf("PatchSuite: %v", err)
	}
	var doc struct {
		Steps []map[string]any `yaml:"steps"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("patched suite does not parse: %v", err)
	}
	if len(doc.Steps) != 1 {
		t.Fatalf("want 1 step, got %d", len(doc.Steps))
	}
	return doc.Steps[0]
}

// TestPatchNeedsNilEqualsEmpty keeps the removed equalStrings semantics: a nil
// draft list and an empty on-disk sequence are equal, so the field is not
// rewritten; any real difference is still written.
func TestPatchNeedsNilEqualsEmpty(t *testing.T) {
	step := patchedStep(t, shrinkDraft())
	needs, ok := step["needs"]
	if !ok {
		t.Fatal("equal needs were removed from the YAML")
	}
	if list, ok := needs.([]any); !ok || len(list) != 0 {
		t.Fatalf("equal needs were rewritten: %#v", needs)
	}

	d := shrinkDraft()
	d.Steps[0].Needs = []string{"setup"}
	step = patchedStep(t, d)
	list, ok := step["needs"].([]any)
	if !ok || len(list) != 1 || list[0] != "setup" {
		t.Fatalf("changed needs were not written: %#v", step["needs"])
	}
}

// TestPatchOutputEndsInNewline keeps the encodeDoc trailing-newline contract.
func TestPatchOutputEndsInNewline(t *testing.T) {
	out, err := PatchSuite([]byte(shrinkSuiteSource), shrinkDraft())
	if err != nil {
		t.Fatalf("PatchSuite: %v", err)
	}
	if len(out) == 0 || !bytes.HasSuffix(out, []byte("\n")) {
		t.Fatalf("patched suite does not end in a newline: %q", out)
	}
}
