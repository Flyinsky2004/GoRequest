package core

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// GR62-N: a draft's first save is one atomic, baseline-empty create of the
// complete edited request. Compiled-only this round (the workflow runs tests
// with -exec=/usr/bin/true -run '^$').

func TestGR62NCreateRequestFromDraftWritesCompleteContentOnce(t *testing.T) {
	p := newWorkspaceProject(t, "Draft Create")
	body, err := ParseBodyText(BodyJSON, `{"amount":42}`)
	if err != nil {
		t.Fatal(err)
	}
	draft := &Request{
		SchemaVersion: SupportedSchemaVersion,
		Protocol:      ProtocolHTTP,
		HTTP: &HTTPDef{
			Method:  "POST",
			URL:     "https://api.example.com/orders?q=1",
			Headers: []KV{{Name: "Content-Type", Value: "application/json"}},
			Body:    body,
		},
	}

	entry, err := p.CreateRequestFromDraft("", "Orders", draft, nil, nil)
	if err != nil {
		t.Fatalf("CreateRequestFromDraft: %v", err)
	}
	if entry.Request == nil {
		t.Fatal("created entry has no request")
	}
	if entry.Request.ID != "orders" || entry.RelPath != "collections/orders.request.yaml" {
		t.Fatalf("identity = %q / %q", entry.Request.ID, entry.RelPath)
	}
	if entry.Request.Name != "Orders" || entry.Request.HTTP.URL != draft.HTTP.URL ||
		entry.Request.HTTP.Method != "POST" {
		t.Fatalf("created request does not carry the edited content: %+v", entry.Request.HTTP)
	}

	// The file is exactly the single encoded write, not a placeholder plus a
	// later merge: it must equal EncodeRequest of the adopted request.
	data, err := os.ReadFile(filepath.Join(p.Store.Root, filepath.FromSlash(entry.RelPath)))
	if err != nil {
		t.Fatal(err)
	}
	want, err := p.EncodeRequest(entry.Request)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("draft file is not the single full write:\n got %q\nwant %q", data, want)
	}
	if entry.BaselineDigest != Digest(data) {
		t.Fatalf("baseline digest = %q, want %q", entry.BaselineDigest, Digest(data))
	}

	// Registration mirrors newRequestWith: index, order and a reopenable file.
	if p.Requests["orders"] != entry {
		t.Fatal("created request is missing from the project index")
	}
	if !slices.Contains(p.Order, "orders") {
		t.Fatalf("created request is missing from Order: %v", p.Order)
	}
	reopened, err := OpenProject(p.Store.Root)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Requests["orders"] == nil || reopened.Requests["orders"].Request.HTTP.URL != draft.HTTP.URL {
		t.Fatalf("reopened project lost the created request: %+v", reopened.Requests["orders"])
	}
}

func TestGR62NCreateRequestFromDraftAvoidsReservedAndExistingIdentities(t *testing.T) {
	p := newWorkspaceProject(t, "Draft Unique")
	existing := saveWorkspaceRequest(t, p, "", "Orders", func(r *Request) {
		r.HTTP.URL = "https://old.example.com/orders"
	})
	before, _, err := p.Store.Read(existing.RelPath)
	if err != nil {
		t.Fatal(err)
	}

	// Another unsaved draft already holds "orders-2" and the -3 candidate path.
	reservedIDs := map[string]bool{"orders-2": true}
	reservedPaths := map[string]bool{"collections/orders-3.request.yaml": true}
	draft := &Request{
		SchemaVersion: SupportedSchemaVersion,
		Protocol:      ProtocolHTTP,
		HTTP:          &HTTPDef{Method: "GET", URL: "https://new.example.com/orders"},
	}
	entry, err := p.CreateRequestFromDraft("", "Orders", draft, reservedIDs, reservedPaths)
	if err != nil {
		t.Fatalf("CreateRequestFromDraft: %v", err)
	}
	if entry.Request.ID != "orders-4" || entry.RelPath != "collections/orders-4.request.yaml" {
		t.Fatalf("identity = %q / %q, want orders-4 / collections/orders-4.request.yaml",
			entry.Request.ID, entry.RelPath)
	}
	if entry.Request.Name != "Orders" {
		t.Fatalf("display name = %q, want Orders (duplicate names keep their own identity)", entry.Request.Name)
	}
	after, _, err := p.Store.Read(existing.RelPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("creating a duplicate-named draft overwrote the existing request file")
	}
	if p.Requests[existing.Request.ID] != existing {
		t.Fatal("existing request index entry was replaced")
	}
}

func TestGR62NCreateRequestFromDraftFailureLeavesStateUntouched(t *testing.T) {
	p := newWorkspaceProject(t, "Draft Failure")
	beforeRequests := len(p.Requests)
	beforeOrder := len(p.Order)

	draft := &Request{
		SchemaVersion: SupportedSchemaVersion,
		Protocol:      ProtocolHTTP,
		HTTP:          &HTTPDef{Method: "GET", URL: "https://example.com"},
	}
	if _, err := p.CreateRequestFromDraft("../escape", "Bad", draft, nil, nil); err == nil {
		t.Fatal("an invalid collection path must be refused")
	}
	if len(p.Requests) != beforeRequests || len(p.Order) != beforeOrder {
		t.Fatalf("a refused draft changed project state: requests %d→%d, order %d→%d",
			beforeRequests, len(p.Requests), beforeOrder, len(p.Order))
	}
	matches, err := filepath.Glob(filepath.Join(p.Store.Root, "collections", "*.request.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("a refused draft wrote files: %v", matches)
	}
}
