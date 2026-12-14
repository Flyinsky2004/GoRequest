package core

import "strings"

// GR62-I: import-generated request ID recognition.
//
// The cURL and collection importers allocate "req-" + sanitizeSlug(name) and
// append the conflict policy's "-copy" or "-copy-N" suffix when the default ID
// is taken (resolveEntityCollision). Project.NewRequest allocates slug(name)
// without the "req-" prefix, so a handwritten request that happens to be named
// like the automatic endpoint (for example "POST orders") never matches.
//
// The tab display layer uses this rather than matching the visible title alone:
// only a request whose stored ID still follows its auto-generated name may be
// displayed with the endpoint-derived title.
func GR62IImportedRequestID(id, name string) bool {
	base := "req-" + sanitizeSlug(name, "curl-request")
	if id == base {
		return true
	}
	rest, ok := strings.CutPrefix(id, base+"-copy")
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	digits, ok := strings.CutPrefix(rest, "-")
	if !ok || digits == "" {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
