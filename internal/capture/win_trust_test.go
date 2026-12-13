//go:build windows

package capture

import "testing"

// GR60 trust-path decision table: compile-only in the build-level round.
// The DLL checks that must never be skipped live before this decision in
// winVerifyBundleDetail.
func TestGR60TrustPlan(t *testing.T) {
	same := [32]byte{0x11}
	other := [32]byte{0x22}
	none := [32]byte{}
	for _, tc := range []struct {
		name                     string
		key                      bool
		desktopAuth, helperAuth  bool
		desktopSigner, helperSig [32]byte
		detail                   string
		formal, pairing          bool
	}{
		{"formal dual-signed", false, true, true, same, same, "", true, false},
		{"formal with embedded key", true, true, true, same, same, "", true, false},
		{"paired unsigned", true, false, false, none, none, "", false, true},
		{"unsigned without key", false, false, false, none, none, "unsigned", false, false},
		{"mixed desktop signed", true, true, false, same, none, "mixed", false, false},
		{"mixed helper signed", true, false, true, none, same, "mixed", false, false},
		{"different leaves", false, true, true, same, other, "signers", false, false},
	} {
		plan, detail := winPlanTrust(tc.key, tc.desktopAuth, tc.helperAuth, tc.desktopSigner, tc.helperSig)
		if detail != tc.detail || plan.formal != tc.formal || plan.pairing != tc.pairing {
			t.Fatalf("%s: plan=%+v detail=%q, want formal=%v pairing=%v detail=%q",
				tc.name, plan, detail, tc.formal, tc.pairing, tc.detail)
		}
	}
}
