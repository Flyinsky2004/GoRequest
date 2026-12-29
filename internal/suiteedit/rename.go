package suiteedit

import (
	"bytes"
	"errors"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"gorequest/internal/core"
	"gorequest/internal/protocolrun"
	"gorequest/internal/runner"
)

var (
	// ErrStepID indicates an invalid or duplicate proposed step ID.
	ErrStepID = errors.New("expected a unique step id matching [A-Za-z_][A-Za-z0-9_-]*")
	// ErrSharedReference prevents rewriting templates outside the suite.
	ErrSharedReference = errors.New("a shared request, plan, variable or authentication source references this id or cannot be verified")
	errUnsafeRename    = errors.New("cannot safely migrate step references; check the suite and reload")
	stepName           = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
	// Match a candidate even when its closing braces or output are missing.
	stepStart = regexp.MustCompile(`\{\{[[:space:]\p{Z}\x{0085}]*steps[[:space:]\p{Z}\x{0085}]*(?:\.|\[)[[:space:]\p{Z}\x{0085}]*([A-Za-z0-9_-]*)`)
	stepEnd   = regexp.MustCompile(`^\.([A-Za-z_][A-Za-z0-9_-]*)[[:space:]\p{Z}\x{0085}]*\}\}`)
)

func (d *Draft) markStepsSaved() {
	for _, st := range d.Steps {
		st.ID = strings.TrimSpace(st.ID)
		st.savedID, st.approvedID, st.IsNew = st.ID, st.ID, false
	}
}

// RenameStep stages a saved step's ID and its local references together. It
// preserves row pointers and leaves the source, baseline and disk untouched.
func (d *Draft) RenameStep(project *core.Project, rowID, id string) error {
	idx := d.StepIndex(rowID)
	if idx < 0 || d.Steps[idx].IsNew || d.Steps[idx].savedID == "" {
		return errUnsafeRename
	}
	if len(id) > 256 || !stepName.MatchString(id) {
		return ErrStepID
	}
	old := d.Steps[idx].ID
	for i, st := range d.Steps {
		if st == nil || st.savedID != "" && st.ID != st.approvedID {
			return errUnsafeRename
		}
		if i != idx && strings.TrimSpace(st.ID) == id {
			return ErrStepID
		}
	}
	if err := d.BuildSuite().ValidateStructure(); err != nil {
		return errUnsafeRename
	}
	candidate := *d
	candidate.Steps = make([]*StepDraft, len(d.Steps))
	for i, st := range d.Steps {
		cp := *st
		cp.Needs = slices.Clone(st.Needs)
		for j, dep := range cp.Needs {
			if dep == old {
				cp.Needs[j] = id
			}
		}
		candidate.Steps[i] = &cp
	}
	candidate.Steps[idx].ID, candidate.Steps[idx].approvedID = id, id
	if err := candidate.checkRenameSources(project); err != nil {
		return err
	}
	// Rehearse the exact save patch against the immutable load snapshot.
	raw, err := PatchSuite(d.Source, &candidate)
	if err != nil {
		return errUnsafeRename
	}
	suite, err := runner.ParseSuite(raw)
	if err != nil || suite.ValidateStructure() != nil || len(suite.Steps) != len(d.Steps) {
		return errUnsafeRename
	}
	for i := range suite.Steps {
		if runner.ValidateAssertions(suite.Steps[i].Assert) != nil {
			return errUnsafeRename
		}
	}
	d.Variables, d.Before, d.After = suite.Variables, suite.Before, suite.After
	for i, st := range d.Steps {
		src := &suite.Steps[i]
		st.ID, st.approvedID, st.Needs = src.ID, src.ID, src.Needs
		st.Before, st.After, st.Assert = src.Before, src.After, src.Assert
	}
	d.PendingID = ""
	return nil
}

// Walk decoded scalars, never comments or raw YAML. Aliases and merge keys
// could give a changed scalar additional, unreviewed consumers.
func walkScalars(n *yaml.Node, path string, visit func(*yaml.Node, string) error) error {
	if n.Kind == yaml.AliasNode || n.Tag == "!!merge" {
		return errUnsafeRename
	}
	if n.Kind == yaml.ScalarNode {
		return visit(n, path)
	}
	for i, child := range n.Content {
		key := path
		if n.Kind == yaml.MappingNode {
			if i%2 == 0 {
				key = ""
			} else {
				key += "/" + n.Content[i-1].Value
			}
		}
		if err := walkScalars(child, key, visit); err != nil {
			return err
		}
	}
	return nil
}

func supportsStepTemplate(path string) bool {
	if strings.HasPrefix(path, "/variables/") {
		return true
	}
	switch path {
	case "/after/set/value", "/steps/before/set/value", "/steps/after/set/value":
		return true
	}
	key, ok := strings.CutPrefix(path, "/steps/assert/")
	if !ok {
		return false
	}
	switch strings.TrimPrefix(key, "body/") {
	case "equals", "notEquals", "in", "contains", "notContains":
		return true
	}
	return false
}

func (d *Draft) patchReferences(root *yaml.Node) error {
	changes := map[string]*StepDraft{}
	dest := map[string]bool{}
	for _, st := range d.Steps {
		if st != nil && st.savedID != "" && st.savedID != st.ID {
			changes[st.savedID] = st
			dest[st.ID] = true
		}
	}
	if len(changes) == 0 {
		return nil
	}
	remaining := runner.DefaultMaxSuiteBytes
	return walkScalars(root, "", func(n *yaml.Node, path string) error {
		s := n.Value
		var out strings.Builder
		last := 0
		for _, m := range stepStart.FindAllStringSubmatchIndex(s, -1) {
			old := s[m[2]:m[3]]
			if old == "" {
				return errUnsafeRename
			}
			st := changes[old]
			if st == nil {
				if dest[old] {
					return errUnsafeRename // would capture an existing reference
				}
				continue
			}
			end := stepEnd.FindStringSubmatch(s[m[3]:])
			if !supportsStepTemplate(path) || !strings.HasSuffix(s[:m[2]], "steps.") || end == nil ||
				!slices.ContainsFunc(st.Extract, func(e runner.Extraction) bool { return e.Name == end[1] }) {
				return errUnsafeRename
			}
			remaining -= int64(len(st.ID))
			if remaining < 0 {
				return errUnsafeRename
			}
			out.WriteString(s[last:m[2]])
			out.WriteString(st.ID)
			last = m[3]
		}
		if last > 0 {
			out.WriteString(s[last:])
			n.Value = out.String()
		}
		return nil
	})
}

// Recheck shared inputs on Apply and again on Save. A changed request on disk
// invalidates the in-memory project snapshot even if its path is unchanged.
func (d *Draft) checkRenameSources(p *core.Project) error {
	ids := map[string]bool{}
	for _, st := range d.Steps {
		if st == nil {
			return errUnsafeRename
		}
		if st.savedID != "" {
			if st.IsNew || st.ID != st.approvedID {
				return errUnsafeRename
			}
			if st.ID != st.savedID {
				ids[st.ID], ids[st.savedID] = true, true
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if p == nil || p.Store == nil || p.File == nil {
		return ErrSharedReference
	}
	check := func(v any) error {
		n, err := nodeFromValue(v)
		if err != nil {
			return ErrSharedReference
		}
		return walkScalars(n, "", func(n *yaml.Node, _ string) error {
			for _, m := range stepStart.FindAllStringSubmatch(n.Value, -1) {
				if m[1] == "" || ids[m[1]] {
					return ErrSharedReference
				}
			}
			return nil
		})
	}
	if check(p.File.Variables) != nil {
		return ErrSharedReference
	}
	for _, env := range p.Environments {
		if env != nil && check(env.Variables) != nil {
			return ErrSharedReference
		}
	}
	seen := map[*core.RequestEntry]bool{}
	for _, st := range d.Steps {
		entry, err := ResolveRequest(p, st.RequestRef)
		if err != nil {
			return ErrSharedReference
		}
		if seen[entry] {
			continue
		}
		seen[entry] = true
		_, digest, err := p.Store.Read(entry.RelPath)
		if err != nil || digest != entry.BaselineDigest || check(entry.Request) != nil || check(entry.CollectionVars) != nil {
			return ErrSharedReference
		}
		auth, err := p.ResolveEffectiveAuth(entry, nil)
		if err != nil || auth != nil && auth.Scheme != nil && check(auth.Scheme) != nil {
			return ErrSharedReference
		}
		if ref, ok := protocolrun.PlanRefFromRequest(entry.Request); ok {
			raw, digest, err := p.Store.ReadBounded(ref.Path, protocolrun.MaxPlanBytes)
			if err != nil || ref.Digest != "" && ref.Digest != digest {
				return ErrSharedReference
			}
			plan, err := protocolrun.DecodePlan(bytes.NewReader(raw))
			if err != nil || check(plan) != nil {
				return ErrSharedReference
			}
		}
	}
	return nil
}
