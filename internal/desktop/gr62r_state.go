package desktop

import (
	"errors"
	"hash/fnv"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"gorequest/internal/core"
)

// GR62-R response provenance state. It is tab-private UI-thread state, freed
// with the Tab: nothing global holds it, and it is never persisted.
//
// The central rule (SPEC §3): what is displayed must say which send it came
// from. An attempt that built its plan records a one-way digest of every edit
// input that decides what would be sent; the response shown for that attempt
// carries the same digest. Comparing the live inputs against it marks the
// response stale after an edit — without using Dirty, because saving does not
// make two different requests equal.
//
// The digest is computed from the raw tab edit fields (method, URL, query,
// headers, auth drafts, timeout, current environment and the body editor's own
// state). It never serializes a core.Body, never resolves variables, never
// reads secrets or files, and never stores user data: body content is hashed
// from the in-memory strings/rows the editor already holds, and the only
// retained display text is the redacted path.

// gr62rSig is a one-way digest of a tab's send-deciding edit inputs. Equality
// means "same request as far as this UI can tell", not a security identity.
type gr62rSig uint64

// gr62rAttempt is one send attempt: where it went (redacted for display), when,
// and the edit-state digest that produced it.
type gr62rAttempt struct {
	ok     bool
	method string
	path   string // path only: no scheme, host, userinfo, query or fragment
	at     time.Time
	sig    gr62rSig
}

// gr62rIssue is a pre-send validation failure (the plan never ran, so it has
// no response). sig scopes it to the edit state that produced it: fixing the
// request hides the issue and restores normal send feedback.
type gr62rIssue struct {
	sig    gr62rSig
	urlErr bool
	port   string // invalid port token without its colon, when known
	detail string // redacted technical detail, shown only on request
	at     time.Time
}

// gr62rState is stored on the Tab (see tab.go). All fields are touched only on
// the UI thread.
type gr62rState struct {
	attempt    gr62rAttempt
	shown      gr62rAttempt // provenance of the response on screen
	hasShown   bool
	issue      *gr62rIssue
	expanded   bool // transient response-height toggle; never persisted
	detailOpen bool // technical-details disclosure in the issue panel

	// bodyDigests caches content digests of a load-time *core.Body by identity,
	// so a large body is walked at most once per replacement instead of every
	// frame. The cache is tab-owned and bounded.
	bodyDigests map[*core.Body]uint64
}

// gr62rOf returns the tab's GR62-R state, creating it on first use. It is nil
// only for a nil tab.
func gr62rOf(tab *Tab) *gr62rState {
	if tab == nil {
		return nil
	}
	if tab.gr62r == nil {
		tab.gr62r = &gr62rState{}
	}
	return tab.gr62r
}

// gr62rMarkAttempt records that a send attempt is starting with a built plan.
// Called on the UI thread by App.send right where the send state is
// established. It clears any pre-send issue because this request did start.
func gr62rMarkAttempt(tab *Tab, req *core.Request, plan *core.Plan, red *core.Redactor) {
	st := gr62rOf(tab)
	if st == nil {
		return
	}
	method := tab.Method
	if req != nil && req.HTTP != nil && strings.TrimSpace(req.HTTP.Method) != "" {
		method = req.HTTP.Method
	}
	target := tab.URL
	if red != nil && plan != nil {
		if sp := red.SanitizePlan(plan); sp != nil && strings.TrimSpace(sp.URL) != "" {
			target = sp.URL
		}
	}
	st.attempt = gr62rAttempt{
		ok:     true,
		method: method,
		path:   gr62rDisplayPath(target),
		at:     time.Now(),
		sig:    st.signature(tab),
	}
	st.issue = nil
	st.detailOpen = false
}

// gr62rMarkShown records that the result on screen now belongs to the newest
// attempt. Called on the UI thread right where a result (success or error) is
// written to the tab, so the provenance always names the send that produced
// what is visible — never the newer send still in flight.
func gr62rMarkShown(tab *Tab) {
	st := gr62rOf(tab)
	if st == nil || !st.attempt.ok {
		return
	}
	st.shown = st.attempt
	st.hasShown = true
}

// gr62rMarkPreSendFailure records a validation failure that stopped the send
// before any connection: the plan build failed, so the tab keeps its previous
// response but must not present it (or its Retry) as this result.
func gr62rMarkPreSendFailure(tab *Tab, red *core.Redactor, err error) {
	st := gr62rOf(tab)
	if st == nil || err == nil {
		return
	}
	detail := err.Error()
	if red != nil {
		if re := red.RedactError(err); re != nil {
			detail = re.Error()
		}
	}
	port, urlErr := gr62rURLFailure(err)
	st.issue = &gr62rIssue{
		sig:    st.signature(tab),
		urlErr: urlErr,
		port:   port,
		detail: detail,
		at:     time.Now(),
	}
	st.detailOpen = false
	if urlErr {
		// Put the caret back in the address bar so the fragment named by the
		// localized hint can be corrected where it lives.
		tab.focusURL = true
	}
}

// gr62rActiveIssue returns the issue that still applies to the current edit
// state, or nil once the request changed.
func gr62rActiveIssue(tab *Tab) *gr62rIssue {
	st := gr62rOf(tab)
	if st == nil || st.issue == nil {
		return nil
	}
	return st.issueAt(st.signature(tab))
}

// gr62rChanged reports whether the live edit inputs differ from the ones that
// produced the response on screen.
func gr62rChanged(tab *Tab) bool {
	st := gr62rOf(tab)
	if st == nil || !st.hasShown {
		return false
	}
	return st.changedAt(st.signature(tab))
}

// gr62rResponseExpanded reports whether the transient expanded-response layout
// is on for this tab.
func gr62rResponseExpanded(tab *Tab) bool {
	st := gr62rOf(tab)
	return st != nil && st.expanded
}

// --- per-frame evaluation -------------------------------------------------

// issueAt scopes the issue to one already-computed digest so a frame hashes the
// edit inputs once.
func (st *gr62rState) issueAt(sig gr62rSig) *gr62rIssue {
	if st == nil || st.issue == nil || st.issue.sig != sig {
		return nil
	}
	return st.issue
}

// changedAt is gr62rChanged for an already-computed digest.
func (st *gr62rState) changedAt(sig gr62rSig) bool {
	return st != nil && st.hasShown && st.shown.sig != sig
}

// signature digests the fields whose changes change what a send would contain.
// At minimum: method, URL, query, headers, auth, body and the current
// environment (an id, never resolved values or credentials).
func (st *gr62rState) signature(tab *Tab) gr62rSig {
	if st == nil || tab == nil {
		return 0
	}
	h := fnv.New64a()
	write := func(parts ...string) {
		var size [8]byte
		for _, s := range parts {
			n := len(s)
			size[0] = byte(n)
			size[1] = byte(n >> 8)
			size[2] = byte(n >> 16)
			size[3] = byte(n >> 24)
			size[4] = byte(n >> 32)
			size[5] = byte(n >> 40)
			size[6] = byte(n >> 48)
			size[7] = byte(n >> 56)
			h.Write(size[:])
			h.Write([]byte(s))
		}
	}
	write("gr62r-sig-v1")
	write(tab.Method, tab.URL, strings.TrimSpace(tab.Timeout))
	env := ""
	if tab.Owner != nil {
		env = tab.Owner.currentEnv()
	}
	write("env", env)

	write("query")
	for _, r := range tab.QueryRows {
		if r == nil {
			continue
		}
		write(gr62rBoolText(r.Enabled), r.Name, r.Value)
	}
	write("headers")
	for _, r := range tab.HeaderRows {
		if r == nil {
			continue
		}
		write(gr62rBoolText(r.Enabled), r.Name, r.Value)
	}
	write("auth",
		tab.AuthMode,
		tab.AuthRefID,
		tab.AuthToken,
		tab.AuthUser,
		tab.AuthPass,
		tab.AuthKeyName,
		tab.AuthKeyIn,
		tab.AuthKeyValue,
		gr62rBoolText(tab.authKeyInOmitted),
		gr62rBoolText(tab.authPassthrough != nil),
	)
	write("body", strconv.FormatUint(st.bodyDigest(tab), 10))
	return gr62rSig(h.Sum64())
}

// bodyDigest digests the effective body edit state. When the Body editor has
// not mutated the loaded body, the effective body is exactly that loaded AST,
// so its content is digested once per identity and cached; otherwise the body
// editor's own fields (mode, source, inline text, form/multipart rows) are
// hashed directly. Neither path serializes a core.Body per frame.
func (st *gr62rState) bodyDigest(tab *Tab) uint64 {
	if st == nil || tab == nil {
		return 0
	}
	var orig *core.Body
	if tab.Entry != nil && tab.Entry.Request != nil && tab.Entry.Request.HTTP != nil {
		orig = tab.Entry.Request.HTTP.Body
	}
	bs := tab.bodyState
	if bs == nil || bs.unsupported || !bs.bodyMutated {
		body := orig
		if bs != nil {
			body = bs.origBody
		}
		return st.origBodyDigest(body)
	}
	h := fnv.New64a()
	write := func(parts ...string) {
		var size [4]byte
		for _, s := range parts {
			n := len(s)
			size[0] = byte(n)
			size[1] = byte(n >> 8)
			size[2] = byte(n >> 16)
			size[3] = byte(n >> 24)
			h.Write(size[:])
			h.Write([]byte(s))
		}
	}
	write("mutable-v1", bs.currentKind(), bs.rawType, bs.loadErr)
	for _, k := range bs.unknownKeys {
		write("key", k)
	}
	write("source", strconv.Itoa(bs.textSource), bs.projectFile, bs.localSlot,
		bs.inlineJSON, bs.inlineXML, bs.inlineText)
	write("bin", strconv.Itoa(bs.binSource), bs.binProjectFile, bs.binLocalSlot,
		bs.binLocalPath, bs.binContentType)
	write("form", strconv.Itoa(bs.formViewMode), bs.formRawText, bs.formErr)
	for _, r := range bs.formRows {
		if r == nil {
			continue
		}
		write("formrow", gr62rBoolText(r.Enabled), r.Name, r.Value, gr62rBoolText(r.Encoded))
		for _, n := range r.Extra {
			write("extra", strconv.FormatUint(gr62rNodeDigest(n), 10))
		}
	}
	write("multipart", bs.multipartErr)
	for _, r := range bs.multipartRows {
		if r == nil {
			continue
		}
		write("part", gr62rBoolText(r.Enabled), r.Name, strconv.Itoa(r.PartSource),
			r.Value, r.ProjectFile, r.LocalSlot, r.FileName, r.ContentType)
		for _, n := range r.Extra {
			write("extra", strconv.FormatUint(gr62rNodeDigest(n), 10))
		}
	}
	return h.Sum64()
}

// origBodyDigest digests a load-time body, caching by identity so repeated
// frames reuse the walk. The cache is bounded; it never outlives the tab.
func (st *gr62rState) origBodyDigest(body *core.Body) uint64 {
	if body == nil {
		return 0
	}
	if d, ok := st.bodyDigests[body]; ok {
		return d
	}
	d := gr62rBodyDigest(body)
	if st.bodyDigests == nil {
		st.bodyDigests = make(map[*core.Body]uint64, 4)
	}
	if len(st.bodyDigests) >= 8 {
		clear(st.bodyDigests)
	}
	st.bodyDigests[body] = d
	return d
}

// gr62rBodyDigest hashes a parsed body definition: only the fields the request
// builder reads (type, file reference and the free-form value subtree).
func gr62rBodyDigest(b *core.Body) uint64 {
	if b == nil {
		return 0
	}
	h := fnv.New64a()
	h.Write([]byte("b1"))
	h.Write([]byte(b.Type))
	h.Write([]byte{0})
	h.Write([]byte(b.File))
	h.Write([]byte{0})
	h.Write([]byte(strconv.FormatUint(gr62rNodeDigest(b.Value), 10)))
	return h.Sum64()
}

// gr62rNodeDigest walks a yaml node in document order. Aliases are hashed by
// name rather than followed, so a crafted document cannot loop the walk.
func gr62rNodeDigest(n *yaml.Node) uint64 {
	if n == nil {
		return 0
	}
	h := fnv.New64a()
	var walk func(node *yaml.Node)
	walk = func(node *yaml.Node) {
		if node == nil {
			h.Write([]byte("nil"))
			return
		}
		h.Write([]byte{byte(node.Kind)})
		h.Write([]byte(node.Tag))
		h.Write([]byte{0})
		h.Write([]byte(node.Value))
		h.Write([]byte{0})
		h.Write([]byte(node.Anchor))
		h.Write([]byte{0})
		if node.Alias != nil {
			h.Write([]byte("alias"))
			return
		}
		h.Write([]byte(strconv.Itoa(len(node.Content))))
		for _, child := range node.Content {
			walk(child)
		}
	}
	walk(n)
	return h.Sum64()
}

// --- display helpers ------------------------------------------------------

func gr62rBoolText(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// gr62rDisplayPath keeps only the URL path for display. It strips scheme,
// host, userinfo, query and fragment so an address with credentials or query
// secrets never lands in tab state.
func gr62rDisplayPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "/"
	}
	if u, err := url.Parse(raw); err == nil {
		if u.Path == "" {
			return "/"
		}
		return u.Path
	}
	// Fallback for a URL the parser rejects: cut at the query/fragment and
	// drop everything before the first path separator of the authority.
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			raw = rest[j:]
		} else {
			raw = "/"
		}
	}
	if raw == "" || raw[0] != '/' {
		return "/" + raw
	}
	return raw
}

// gr62rURLFailure classifies a plan-build error as a URL problem and extracts
// the invalid port token when one is named. Only address failures qualify:
// transport errors (an OAuth token request also yields *url.Error, with Op
// "Get"/"Post") must not be blamed on the request address.
//
// core.BuildTrackedPlanWithOptions reports its own url.Parse failure as a
// plain `invalid url %q: %v` error, which erases the *url.Error type, so the
// builder's stable English wrappers are recognized by message as well.
func gr62rURLFailure(err error) (port string, isURL bool) {
	if err == nil {
		return "", false
	}
	var uerr *url.Error
	if errors.As(err, &uerr) {
		if uerr.Op != "parse" {
			return "", false
		}
		return gr62rPortToken(uerr.Err.Error()), true
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "invalid url "):
		return gr62rPortToken(msg), true
	case strings.Contains(msg, "must be absolute (scheme and host)"):
		return "", true
	case strings.Contains(msg, "request url is empty"):
		return "", true
	}
	return "", false
}

// gr62rPortToken extracts the token from Go's `invalid port ":abc" after host`
// wording, without its colon.
func gr62rPortToken(msg string) string {
	const prefix = `invalid port "`
	i := strings.Index(msg, prefix)
	if i < 0 {
		return ""
	}
	rest := msg[i+len(prefix):]
	j := strings.IndexByte(rest, '"')
	if j <= 0 {
		return ""
	}
	token := strings.TrimPrefix(rest[:j], ":")
	if token == "" {
		token = rest[:j]
	}
	return token
}
