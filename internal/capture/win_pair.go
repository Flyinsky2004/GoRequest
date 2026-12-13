//go:build windows

package capture

import (
	"crypto/ed25519"
	"runtime"
	"strings"

	"gorequest/internal/winpair"
)

// winPairPublicKey is empty in ordinary source builds. A paired packaging
// run injects its 32-byte Ed25519 public key through a generated
// zz_gr60_pair_windows.go file before compiling both the desktop and the
// helper, and removes that file afterwards. Never set this from an
// environment variable or a file next to the executables.
var winPairPublicKey []byte

// winPairKey returns the embedded pairing key, or nil when this build was
// not packaged through the GR60 paired flow.
func winPairKey() ed25519.PublicKey {
	if len(winPairPublicKey) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(winPairPublicKey)
}

// winPairArch maps the running architecture to the pairing format.
func winPairArch() (winpair.Arch, bool) {
	switch runtime.GOARCH {
	case "amd64":
		return winpair.ArchAMD64, true
	case "arm64":
		return winpair.ArchARM64, true
	}
	return 0, false
}

// winPairRole returns the pairing role for one of the two fixed executable
// names. The Wintun DLL and any other image is never a pairing role.
func winPairRole(name string) (winpair.Role, bool) {
	switch {
	case strings.EqualFold(name, winDesktop):
		return winpair.RoleDesktop, true
	case strings.EqualFold(name, winHelper):
		return winpair.RoleHelper, true
	}
	return 0, false
}
