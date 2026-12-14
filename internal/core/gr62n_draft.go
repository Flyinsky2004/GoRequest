package core

import (
	"fmt"
	"path/filepath"
	"strings"
)

// GR62-N: the first save of an in-memory quick draft. The draft lives only in
// desktop memory; the project must never contain a placeholder for it. This
// file owns the only write: one baseline-empty SaveChecked with the complete,
// already-edited request, followed by the same in-memory registration
// newRequestWith performs (Requests, Order, collection tree, inherited vars).
// A failure leaves both the disk and the project untouched; there is nothing to
// roll back and no DeleteRequest cleanup.

// CreateRequestFromDraft atomically creates a new request from edited draft
// content. collectionRel is relative to collections/ ("" for the root); name is
// the display name. reservedIDs and reservedPaths advertise identities and
// candidate paths held by other unsaved drafts in the caller, so two in-memory
// drafts can never select the same identity or path. A duplicate display name
// gets a fresh ID and file path through uniqueRequestIdentity; an existing file
// is never overwritten.
func (p *Project) CreateRequestFromDraft(collectionRel, name string, draft *Request, reservedIDs, reservedPaths map[string]bool) (*RequestEntry, error) {
	if p == nil || p.Store == nil {
		return nil, configErrorf("project or store is nil")
	}
	if draft == nil {
		return nil, configErrorf("draft request is nil")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "New Request"
	}
	colRel, err := sanitizeCollectionRel(collectionRel)
	if err != nil {
		return nil, err
	}
	id, rel := uniqueDraftRequestIdentity(p, colRel, name, reservedIDs, reservedPaths)

	// The complete edited content is written as-is; only the identity and the
	// display name are authoritative here.
	stored := *draft
	if stored.SchemaVersion == 0 {
		stored.SchemaVersion = SupportedSchemaVersion
	}
	stored.ID = id
	stored.Name = name
	if strings.TrimSpace(stored.Protocol) == "" {
		stored.Protocol = ProtocolHTTP
	}
	data, err := p.EncodeRequest(&stored)
	if err != nil {
		return nil, err
	}
	if err := p.Store.SaveChecked(rel, data, ""); err != nil {
		return nil, err
	}

	entry := &RequestEntry{
		Request:        &stored,
		RelPath:        rel,
		BaselineDigest: Digest(data),
		CollectionVars: p.collectionVarsFor(rel, p.colByDir),
	}
	p.Requests[id] = entry
	p.Order = append(p.Order, id)
	p.rebuildTree()
	return entry, nil
}

// uniqueDraftRequestIdentity chooses an identity and path for a draft first
// save. It starts from uniqueRequestIdentity (the same rule transfers use) and,
// when another unsaved draft already reserved that identity or path, advances
// the shared numeric suffix until both are free in the project and in the
// reserved sets.
func uniqueDraftRequestIdentity(p *Project, collectionRel, name string, reservedIDs, reservedPaths map[string]bool) (id, rel string) {
	id, rel = uniqueRequestIdentity(p, collectionRel, name, "", "")
	if !reservedIDs[id] && !reservedPaths[rel] {
		return id, rel
	}
	base := Slug(name)
	if base == "" {
		base = "request"
	}
	dir := collectionsDirOf(collectionRel)
	prefix := ""
	if collectionRel != "" {
		prefix = Slug(filepath.Base(collectionRel)) + "."
	}
	for i := 2; ; i++ {
		candID := fmt.Sprintf("%s%s-%d", prefix, base, i)
		candRel := filepath.ToSlash(filepath.Join(dir, fmt.Sprintf("%s-%d.request.yaml", base, i)))
		if p.Requests[candID] == nil && !reservedIDs[candID] &&
			!p.Store.Exists(candRel) && !reservedPaths[candRel] {
			return candID, candRel
		}
	}
}
