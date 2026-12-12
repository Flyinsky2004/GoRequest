package maclocal

import (
	"strings"
	"testing"
)

func TestLocalReceipt(t *testing.T) {
	p := Pair{501, strings.Repeat("ab", 20), strings.Repeat("cd", 20)}
	if got, ok := parseReceipt([]byte(p.String())); !ok || p != got {
		t.Fatal("pair did not round trip")
	}
	for _, s := range []string{
		"", p.String() + "x", strings.TrimSpace(p.String()),
		strings.Replace(p.String(), "GR1", "GR2", 1),
		strings.Replace(p.String(), "501", "0501", 1),
		Pair{0, p.Desktop, p.Helper}.String(),
		Pair{501, p.Helper, p.Helper}.String(),
		Pair{501, p.Desktop, p.Helper[:38]}.String(),
		Pair{501, p.Desktop, strings.Repeat("x", 40)}.String(),
	} {
		if _, ok := parseReceipt([]byte(s)); ok {
			t.Errorf("accepted invalid receipt %q", s)
		}
	}
}

func TestLocalSignaturePolicy(t *testing.T) {
	hash := strings.Repeat("cd", 20)
	details := "Identifier=" + DesktopID + "\nCodeDirectory v=20500 flags=0x10002(adhoc,runtime) hashes=4+3\nCandidateCDHash sha256=" + hash + "\nCDHash=" + hash + "\nSignature=adhoc\nTeamIdentifier=not set\n"
	if adHocHash(details, DesktopID) != hash {
		t.Fatal("rejected local desktop")
	}
	for _, s := range []string{
		strings.Replace(details, DesktopID, HelperID, 1),
		strings.Replace(details, "0x10002(adhoc,runtime)", "0x2(adhoc)", 1),
		strings.Replace(details, "Signature=adhoc", "Signature size=100", 1),
		strings.Replace(details, "sha256", "sha1", 1),
		details + "Authority=Developer ID Application\n",
		details + "TeamIdentifier=ABCD123456\n",
		details + "CDHash=" + hash + "\n",
	} {
		if adHocHash(s, DesktopID) != "" {
			t.Fatal("accepted invalid signature details", s)
		}
	}
	for _, path := range []string{"relative.app", "/Applications/a/../b.app", "/Applications/a\nSignature=adhoc.app"} {
		if validPath(path) {
			t.Errorf("accepted %q", path)
		}
	}
}
