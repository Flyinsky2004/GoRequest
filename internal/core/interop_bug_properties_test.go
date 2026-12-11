package core

// GR52-B: properties for d67054d (repeated cURL imports stay independent).
//
// The fix has three independent consequences, each covered by its own
// deterministic generated property below:
//   1. StageCURLImport defaults to ConflictRenameNewID, so repeated imports
//      allocate distinct IDs and paths instead of failing or overwriting.
//   2. diskRequestIDs reserves IDs that exist on disk even when the in-memory
//      project is stale.
//   3. ImportPlan.Apply rejects a stale plan whose request ID was taken at
//      another path after staging, and a re-plan allocates a fresh copy.
//
// The task's build-level pass only compiles these tests; the report lists the
// command that runs the properties.

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"testing"
)

const gr52bCURL = `curl -X POST https://api.example.com/v1/orders -H 'Content-Type: application/json' -d '{"item":"book"}'`

func gr52bNewCURLProject(t *testing.T) *Project {
	t.Helper()
	p, err := NewProject(t.TempDir(), "GR52-B CURL Properties")
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}
	return p
}

func gr52bReadStore(t *testing.T, p *Project, rel string) []byte {
	t.Helper()
	data, _, err := p.Store.Read(rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return data
}

// TestBugPropertyRepeatedCURLImportsStayIndependent imports the same command
// repeatedly across command/name/folder/copies dimensions. Every copy must get
// a fresh ID and path, keep the source method/URL/display name, leave earlier
// copies byte-identical, and survive a project reopen.
func TestBugPropertyRepeatedCURLImportsStayIndependent(t *testing.T) {
	commands := []struct {
		curl   string
		method string
		url    string
	}{
		{`curl -X GET https://api.example.com/v1/items`, "GET", "https://api.example.com/v1/items"},
		{`curl -X POST https://api.example.com/v1/orders -H 'Content-Type: application/json' -d '{"item":"book"}'`, "POST", "https://api.example.com/v1/orders"},
		{`curl -X PUT https://api.example.com/v1/orders/42 -d 'status=ready'`, "PUT", "https://api.example.com/v1/orders/42"},
	}
	names := []string{"Create Order", "创建订单", "order copy"}
	folders := []string{"", "orders", "订单"}
	for _, cmd := range commands {
		for _, name := range names {
			for _, folder := range folders {
				for _, copies := range []int{2, 3} {
					cmd, name, folder, copies := cmd, name, folder, copies
					t.Run(fmt.Sprintf("cmd=%s name=%q folder=%q copies=%d", cmd.method, name, folder, copies), func(t *testing.T) {
						p := gr52bNewCURLProject(t)
						ids := make([]string, 0, copies)
						rels := make([]string, 0, copies)
						var firstDigest string

						for i := 0; i < copies; i++ {
							plan, err := StageCURLImport(p, cmd.curl, ImportOptions{
								TargetFolderRel:    folder,
								DefaultRequestName: name,
							})
							if err != nil {
								t.Fatalf("copy %d: StageCURLImport: %v", i, err)
							}
							prev := plan.Preview()
							if prev.ConflictPolicy != ConflictRenameNewID {
								t.Fatalf("copy %d: default cURL policy = %q, want %q", i, prev.ConflictPolicy, ConflictRenameNewID)
							}
							if !prev.CanApply {
								t.Fatalf("copy %d: not applicable: conflicts=%v summary=%q", i, prev.Conflicts, prev.Summary)
							}
							if planIDs := plan.ImportedRequestIDs(); len(planIDs) != 1 || len(prev.IDMappings) != 1 {
								t.Fatalf("copy %d: ids=%v mappings=%v", i, planIDs, prev.IDMappings)
							}
							id := plan.ImportedRequestIDs()[0]
							rel := path.Clean(prev.IDMappings[0].TargetPath)
							if slices.Contains(ids, id) {
								t.Fatalf("copy %d reused ID %q; ids=%v", i, id, ids)
							}
							if slices.Contains(rels, rel) {
								t.Fatalf("copy %d reused path %q; paths=%v", i, rel, rels)
							}
							if i > 0 && !prev.IDMappings[0].Renamed {
								t.Fatalf("copy %d should be marked renamed: %+v", i, prev.IDMappings[0])
							}
							if folder == "" {
								if path.Dir(rel) != "collections" {
									t.Fatalf("copy %d: path %q is not under collections", i, rel)
								}
							} else if !pathHasPrefix(rel, path.Join("collections", folder)) {
								t.Fatalf("copy %d: path %q is not under collections/%s", i, rel, folder)
							}

							if _, err := plan.Apply(); err != nil {
								t.Fatalf("copy %d: Apply: %v", i, err)
							}
							entry := p.Requests[id]
							if entry == nil || entry.Request == nil {
								t.Fatalf("copy %d: request %q missing after Apply (have %v)", i, id, p.Order)
							}
							if entry.Request.Name != name {
								t.Fatalf("copy %d: display name = %q, want %q", i, entry.Request.Name, name)
							}
							if entry.Request.HTTP == nil || entry.Request.HTTP.Method != cmd.method || entry.Request.HTTP.URL != cmd.url {
								t.Fatalf("copy %d: request = %+v, want %s %s", i, entry.Request.HTTP, cmd.method, cmd.url)
							}

							data := gr52bReadStore(t, p, rel)
							if i == 0 {
								firstDigest = Digest(data)
							} else if got := Digest(gr52bReadStore(t, p, rels[0])); got != firstDigest {
								t.Fatalf("copy %d changed the first copy at %q", i, rels[0])
							}
							ids = append(ids, id)
							rels = append(rels, rel)
						}

						reopened, err := OpenProject(p.Dir)
						if err != nil {
							t.Fatalf("OpenProject: %v", err)
						}
						if len(reopened.Requests) != copies {
							t.Fatalf("reopened project has %d requests, want %d (%v)", len(reopened.Requests), copies, reopened.Order)
						}
						for _, id := range ids {
							if reopened.Requests[id] == nil {
								t.Fatalf("reopened project lost %q", id)
							}
						}
					})
				}
			}
		}
	}
}

func pathHasPrefix(rel, prefix string) bool {
	rel = path.Clean(rel)
	prefix = path.Clean(prefix)
	return rel == prefix || len(rel) > len(prefix) && rel[:len(prefix)+1] == prefix+"/"
}

// TestBugPropertyDiskRequestIDsReserveStaleMemory creates a request file on
// disk without reloading the project, then imports a cURL that would choose
// the same desired ID. The import must rename rather than reuse the on-disk ID
// or path, and the existing file must stay byte-identical.
func TestBugPropertyDiskRequestIDsReserveStaleMemory(t *testing.T) {
	names := []string{"Create Order", "创建订单", "order copy"}
	folders := []string{"target", "target/订单", "other"}
	for _, name := range names {
		for _, folder := range folders {
			name, folder := name, folder
			t.Run(fmt.Sprintf("name=%q folder=%q", name, folder), func(t *testing.T) {
				p := gr52bNewCURLProject(t)
				desiredID := "req-" + sanitizeSlug(name, "curl-request")
				existingRel := path.Join("collections", "existing", desiredID+".request.yaml")
				existing := &Request{
					SchemaVersion: SupportedSchemaVersion,
					ID:            desiredID,
					Name:          "Existing On Disk",
					Protocol:      "http",
					HTTP:          &HTTPDef{Method: "GET", URL: "https://example.com/existing"},
				}
				data, err := p.EncodeRequest(existing)
				if err != nil {
					t.Fatalf("EncodeRequest: %v", err)
				}
				if err := p.Store.WriteAtomic(existingRel, data); err != nil {
					t.Fatalf("write existing request: %v", err)
				}
				if _, ok := p.Requests[desiredID]; ok {
					t.Fatalf("test setup expected stale memory without %q", desiredID)
				}

				plan, err := StageCURLImport(p, gr52bCURL, ImportOptions{
					TargetFolderRel:    folder,
					DefaultRequestName: name,
				})
				if err != nil {
					t.Fatalf("StageCURLImport: %v", err)
				}
				prev := plan.Preview()
				if !prev.CanApply {
					t.Fatalf("not applicable: conflicts=%v summary=%q", prev.Conflicts, prev.Summary)
				}
				mapping := prev.IDMappings[0]
				if mapping.TargetID == desiredID {
					t.Fatalf("import reused the on-disk ID %q", desiredID)
				}
				if path.Clean(mapping.TargetPath) == existingRel {
					t.Fatalf("import reused the on-disk path %q", existingRel)
				}
				if mapping.Action != "rename" || !mapping.Renamed {
					t.Fatalf("mapping = %+v, want a renamed copy", mapping)
				}
				if _, err := plan.Apply(); err != nil {
					t.Fatalf("Apply: %v", err)
				}
				if got := Digest(gr52bReadStore(t, p, existingRel)); got != Digest(data) {
					t.Fatalf("existing on-disk request was modified")
				}

				reopened, err := OpenProject(p.Dir)
				if err != nil {
					t.Fatalf("OpenProject: %v", err)
				}
				if reopened.Requests[desiredID] == nil {
					t.Fatalf("reopened project lost the existing request %q", desiredID)
				}
				if reopened.Requests[mapping.TargetID] == nil {
					t.Fatalf("reopened project lost imported copy %q", mapping.TargetID)
				}
				if len(reopened.Requests) != 2 {
					t.Fatalf("reopened project has %d requests, want 2 (%v)", len(reopened.Requests), reopened.Order)
				}
			})
		}
	}
}

// TestBugPropertyStaleCURLPlanCannotDuplicateID stages a plan, creates another
// request with the planned ID at a different path on disk, and checks that
// Apply refuses the stale plan without writing. A re-plan must then choose a
// fresh ID and preserve both requests.
func TestBugPropertyStaleCURLPlanCannotDuplicateID(t *testing.T) {
	names := []string{"Create Order", "创建订单"}
	folders := []string{"a", "b"}
	for _, name := range names {
		for _, folder := range folders {
			name, folder := name, folder
			t.Run(fmt.Sprintf("name=%q folder=%q", name, folder), func(t *testing.T) {
				p := gr52bNewCURLProject(t)
				opts := ImportOptions{TargetFolderRel: folder, DefaultRequestName: name}
				plan, err := StageCURLImport(p, gr52bCURL, opts)
				if err != nil {
					t.Fatalf("StageCURLImport: %v", err)
				}
				prev := plan.Preview()
				if !prev.CanApply {
					t.Fatalf("plan not applicable: conflicts=%v summary=%q", prev.Conflicts, prev.Summary)
				}
				id := plan.ImportedRequestIDs()[0]
				rel := path.Clean(prev.IDMappings[0].TargetPath)

				// Another window commits the same ID at a different path
				// after this plan was previewed.
				intruderRel := path.Join("collections", "intruder", id+".request.yaml")
				if rel == intruderRel {
					t.Fatalf("test setup produced identical paths %q", rel)
				}
				intruder := &Request{
					SchemaVersion: SupportedSchemaVersion,
					ID:            id,
					Name:          "Intruder",
					Protocol:      "http",
					HTTP:          &HTTPDef{Method: "GET", URL: "https://example.com/intruder"},
				}
				intruderBytes, err := p.EncodeRequest(intruder)
				if err != nil {
					t.Fatalf("EncodeRequest: %v", err)
				}
				if err := p.Store.WriteAtomic(intruderRel, intruderBytes); err != nil {
					t.Fatalf("write intruder: %v", err)
				}

				if _, err := plan.Apply(); !errors.Is(err, ErrRequestIDConflict) || !IsStaleImportConflict(err) {
					t.Fatalf("stale plan Apply = %v, want ErrRequestIDConflict", err)
				}
				if p.Store.Exists(rel) {
					t.Fatalf("rejected plan wrote its file at %q", rel)
				}
				if got := Digest(gr52bReadStore(t, p, intruderRel)); got != Digest(intruderBytes) {
					t.Fatalf("rejected plan modified the intruder file")
				}

				replanned, err := StageCURLImport(p, gr52bCURL, opts)
				if err != nil {
					t.Fatalf("re-plan StageCURLImport: %v", err)
				}
				if got := replanned.ImportedRequestIDs()[0]; got == id {
					t.Fatalf("re-plan reused the occupied ID %q", id)
				}
				if _, err := replanned.Apply(); err != nil {
					t.Fatalf("re-plan Apply: %v", err)
				}

				reopened, err := OpenProject(p.Dir)
				if err != nil {
					t.Fatalf("OpenProject: %v", err)
				}
				if len(reopened.Requests) != 2 {
					t.Fatalf("reopened project has %d requests, want 2 (%v)", len(reopened.Requests), reopened.Order)
				}
				if reopened.Requests[id] == nil || reopened.Requests[replanned.ImportedRequestIDs()[0]] == nil {
					t.Fatalf("expected both distinct requests, have %v", reopened.Order)
				}
			})
		}
	}
}
