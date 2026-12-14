package core

import "testing"

// GR62-I: automatic-name detection follows the importers' ID allocation, not
// just the visible name.
func TestGR62IImportedRequestID(t *testing.T) {
	cases := []struct {
		id    string
		name  string
		match bool
	}{
		{"req-post-orders", "POST orders", true},
		{"req-post-v1-orders", "POST v1/orders", true},
		{"req-post-orders-copy", "POST orders", true},
		{"req-post-orders-copy-2", "POST orders", true},
		{"req-post-orders-copy-17", "POST orders", true},
		{"req-post-orders-copyx", "POST orders", false},
		{"req-post-orders-copy-", "POST orders", false},
		{"req-post-orders-copy-2x", "POST orders", false},
		// Project.NewRequest uses the slug without the import prefix.
		{"post-orders", "POST orders", false},
		{"post-orders-copy", "POST orders", false},
		// A renamed import keeps the old ID.
		{"req-post-items", "POST orders", false},
		// A name whose own slug ends in "copy" still matches exactly.
		{"req-post-copy-copy", "POST copy", true},
	}
	for _, tc := range cases {
		if got := GR62IImportedRequestID(tc.id, tc.name); got != tc.match {
			t.Errorf("GR62IImportedRequestID(%q, %q) = %v, want %v", tc.id, tc.name, got, tc.match)
		}
	}
}
