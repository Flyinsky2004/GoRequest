package desktop

import (
	"net/url"
	"strings"

	"gorequest/internal/core"
)

// GR62-I: display-layer tab naming for automatically generated request names.
//
// The stored request name is never changed: only the tab strip, its tooltip and
// the "Open Tabs" menu use these derived labels. A name counts as automatic
// only when it exactly matches what the creating flow generated for the current
// request (a cURL importer "METHOD endpoint" name or a capture draft
// "METHOD URL" title). Handwritten or renamed names never match, so they stay
// verbatim and no word is dropped.

const gr62iCaptureDraftIDPrefix = "capture-draft-"

// gr62iTabLabel returns the visible title for a tab: the derived endpoint for
// an automatically named request tab, otherwise the raw title.
func gr62iTabLabel(tab *Tab) string {
	if tab == nil {
		return ""
	}
	if label, _, auto := gr62iTabAutoDisplay(tab); auto {
		return label
	}
	return tab.Title
}

// gr62iTabAutoDisplay reports the automatic display title and host when the
// tab's title is still the stock auto-generated name for its request.
func gr62iTabAutoDisplay(tab *Tab) (label, host string, auto bool) {
	if tab == nil || tab.Kind != "request" || tab.Entry == nil || tab.Entry.Request == nil {
		return "", "", false
	}
	req := tab.Entry.Request
	if req.Protocol != "" && req.Protocol != core.ProtocolHTTP {
		return "", "", false
	}
	method := strings.ToUpper(strings.TrimSpace(tab.Method))
	if method == "" && req.HTTP != nil {
		method = strings.ToUpper(strings.TrimSpace(req.HTTP.Method))
	}
	if method == "" {
		return "", "", false
	}
	title := strings.TrimSpace(tab.Title)
	prefix := method + " "
	if !strings.HasPrefix(title, prefix) {
		return "", "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(title, prefix))
	if rest == "" {
		return "", "", false
	}

	// cURL/collection imports derive "METHOD <path without leading slash>", or
	// the host when the URL has no endpoint. The stored ID must still follow
	// the importer's generated name (including the conflict "-copy" suffix):
	// handwritten requests use NewRequest's slug-only ID, and a renamed import
	// no longer matches its old ID, so both keep their title verbatim.
	if req.HTTP != nil && core.GR62IImportedRequestID(req.ID, req.Name) {
		if u, err := url.Parse(strings.TrimSpace(req.HTTP.URL)); err == nil && u.Host != "" {
			endpoint := strings.Trim(u.Path, "/")
			switch {
			case endpoint != "" && rest == endpoint:
				return "/" + endpoint, u.Host, true
			case (u.Path == "" || u.Path == "/") && strings.EqualFold(rest, u.Host):
				return u.Host, u.Host, true
			}
		}
	}

	// Capture drafts use "METHOD <absolute URL>"; the remainder must still be
	// the captured address so a renamed draft is left alone.
	if strings.HasPrefix(req.ID, gr62iCaptureDraftIDPrefix) {
		if hosted, h, ok := gr62iAutoURLDisplay(rest); ok {
			matchesCapture := gr62iURLMatches(rest, tab.URL)
			if !matchesCapture && req.HTTP != nil {
				matchesCapture = gr62iURLMatches(rest, req.HTTP.URL)
			}
			// Capture titles are truncated to 80 bytes, so a long captured URL
			// stays auto when the stored address extends the remainder.
			if !matchesCapture && strings.HasPrefix(tab.URL, rest) {
				matchesCapture = true
			}
			if !matchesCapture && req.HTTP != nil && strings.HasPrefix(req.HTTP.URL, rest) {
				matchesCapture = true
			}
			if matchesCapture {
				return hosted, h, true
			}
		}
		if strings.HasPrefix(rest, "/") {
			pathMatches := gr62iPathMatches(rest, tab.URL)
			if !pathMatches && req.HTTP != nil {
				pathMatches = gr62iPathMatches(rest, req.HTTP.URL)
			}
			if pathMatches {
				return rest, "", true
			}
		}
	}
	return "", "", false
}

// gr62iPathMatches reports whether raw parses to the given path, whether raw is
// a path-only value or an absolute URL.
func gr62iPathMatches(path, raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return u.Path == path
}

// gr62iAutoURLDisplay turns an absolute URL into a path-first display label and
// its host, falling back to the host for a root path.
func gr62iAutoURLDisplay(raw string) (label, host string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Scheme == "" {
		return "", "", false
	}
	path := strings.TrimRight(u.Path, "/")
	if path == "" {
		return u.Host, u.Host, true
	}
	return path, u.Host, true
}

// gr62iURLMatches reports whether a and b address the same host and path,
// ignoring userinfo, query and fragment.
func gr62iURLMatches(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua.Host == "" || ub.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) &&
		strings.EqualFold(ua.Host, ub.Host) &&
		ua.EscapedPath() == ub.EscapedPath()
}

// gr62iTabHost returns the auto-derived host for a tab, or "" when the tab is
// not automatically named.
func gr62iTabHost(tab *Tab) string {
	_, host, auto := gr62iTabAutoDisplay(tab)
	if !auto {
		return ""
	}
	return host
}

// gr62iTabHostBadge returns the host that disambiguates a tab when another
// auto-named tab shares the same visible title but points at a different host.
func gr62iTabHostBadge(ps *projectState, tab *Tab) string {
	if ps == nil || tab == nil {
		return ""
	}
	label, host, auto := gr62iTabAutoDisplay(tab)
	if !auto || host == "" {
		return ""
	}
	for _, other := range ps.tabs {
		if other == tab || other.Kind != "request" {
			continue
		}
		otherLabel, otherHost, otherAuto := gr62iTabAutoDisplay(other)
		if otherAuto && otherHost != "" && otherLabel == label && !strings.EqualFold(otherHost, host) {
			return host
		}
	}
	return ""
}

// gr62iTabStripTitle is the title drawn in the tab strip. When equal paths
// collide across hosts the host is appended after the path, so the endpoint
// stays readable first and the entries remain distinguishable.
func gr62iTabStripTitle(ps *projectState, tab *Tab) string {
	title := gr62iTabLabel(tab)
	if host := gr62iTabHostBadge(ps, tab); host != "" {
		title += " · " + host
	}
	return title
}

// gr62iTabHint returns the full hover hint for a tab: the stored request name
// and the redacted host+path address. Userinfo, query and fragment are dropped
// so the hint never introduces a new leak.
func gr62iTabHint(tab *Tab) string {
	if tab == nil || tab.Kind != "request" {
		return ""
	}
	parts := make([]string, 0, 3)
	title := strings.TrimSpace(tab.Title)
	if method := strings.ToUpper(strings.TrimSpace(tab.Method)); method != "" && !strings.HasPrefix(title, method+" ") {
		parts = append(parts, method)
	}
	if title != "" {
		parts = append(parts, title)
	}
	if addr := gr62iTabAddress(tab); addr != "" && !strings.Contains(title, addr) {
		parts = append(parts, addr)
	}
	return strings.Join(parts, " · ")
}

// gr62iTabAddress returns scheme://host/path for the tab's request when the URL
// is parseable. It never includes userinfo or query values.
func gr62iTabAddress(tab *Tab) string {
	if tab == nil || tab.Entry == nil || tab.Entry.Request == nil || tab.Entry.Request.HTTP == nil {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(tab.Entry.Request.HTTP.URL))
	if err != nil || u.Host == "" || u.Scheme == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}
