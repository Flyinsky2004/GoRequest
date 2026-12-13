//go:build windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// privateTempDir creates a one-time directory under the user's temp folder
// whose DACL is protected and grants only the current user. A file created
// inside inherits that single ACE. Windows file modes (0600/0700) do not
// form an access-control boundary, so the one-time Ed25519 seed must not
// rely on them.
func privateTempDir(prefix string) (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return "", err
	}
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	base := os.TempDir()
	for i := 0; i < 32; i++ {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		dir := filepath.Join(base, prefix+hex.EncodeToString(raw[:]))
		err := windows.CreateDirectory(windows.StringToUTF16Ptr(dir), &sa)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return "", err
		}
	}
	return "", errors.New("could not create a unique private directory")
}
