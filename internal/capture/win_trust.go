//go:build windows

package capture

import (
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winDesktop = "GoRequest.exe"
	winHelper  = "gorequest-tun-win.exe"
	winDLL     = "wintun.dll"
)

// SHA-256 of the individual bin/<arch>/wintun.dll members of the 0.14.1
// distribution, in addition to OS signature verification. Recheck against
// https://www.wintun.net/ when updating the package.
func winRelease(arch string) (uint16, string) {
	switch arch {
	case "amd64":
		return pe.IMAGE_FILE_MACHINE_AMD64, "e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce"
	case "arm64":
		return pe.IMAGE_FILE_MACHINE_ARM64, "f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80"
	}
	return 0, ""
}

type winBundle struct {
	dir   string
	files []*os.File
}

func (b *winBundle) close() {
	for i := len(b.files) - 1; i >= 0; i-- {
		b.files[i].Close()
	}
}

// Hold each directory against rename and each image against replacement or
// writing through launch/load. Exclude junctions, UNC, alternate streams and
// aliases that resolve to a different path.
func (b *winBundle) lock(path string, dir bool) (*os.File, error) {
	access, share := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ)
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if dir {
		access = windows.FILE_READ_ATTRIBUTES
		share |= windows.FILE_SHARE_WRITE
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, ErrComponent
	}
	f := os.NewFile(uintptr(h), path)
	b.files = append(b.files, f)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		return nil, ErrComponent
	}
	var buf [windows.MAX_PATH + 4]uint16
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || n >= uint32(len(buf)) || !strings.EqualFold(windows.UTF16ToString(buf[:n]), `\\?\`+path) {
		return nil, ErrComponent
	}
	return f, nil
}

func winImage(f io.ReaderAt, machine uint16, dll bool) bool {
	var dos [64]byte
	var nt [26]byte
	if _, err := f.ReadAt(dos[:], 0); err != nil || string(dos[:2]) != "MZ" {
		return false
	}
	if _, err := f.ReadAt(nt[:], int64(binary.LittleEndian.Uint32(dos[60:]))); err != nil {
		return false
	}
	return string(nt[:4]) == "PE\x00\x00" && binary.LittleEndian.Uint16(nt[4:]) == machine &&
		(binary.LittleEndian.Uint16(nt[22:])&pe.IMAGE_FILE_DLL != 0) == dll && binary.LittleEndian.Uint16(nt[24:]) == 0x20b
}

func winVerifyBundle(self string) (*winBundle, error) {
	machine, hash := winRelease(runtime.GOARCH)
	var process, native uint16
	if machine == 0 || windows.IsWow64Process2(windows.CurrentProcess(), &process, &native) != nil || native != machine || process != 0 {
		return nil, ErrComponent
	}
	path, err := os.Executable()
	if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || len(filepath.VolumeName(path)) != 2 ||
		strings.Contains(path[2:], ":") || !strings.EqualFold(filepath.Base(path), self) ||
		windows.GetDriveType(windows.StringToUTF16Ptr(path[:3])) != windows.DRIVE_FIXED {
		return nil, ErrComponent
	}
	b := &winBundle{dir: filepath.Dir(path)}
	ok := false
	defer func() {
		if !ok {
			b.close()
		}
	}()
	for i := 3; i < len(path); i++ {
		if path[i] == '\\' {
			if _, err := b.lock(path[:i], true); err != nil {
				return nil, err
			}
		}
	}
	var publisher [32]byte
	for _, name := range []string{winDesktop, winHelper, winDLL} {
		f, err := b.lock(filepath.Join(b.dir, name), false)
		if err != nil || !winImage(f, machine, name == winDLL) {
			return nil, ErrComponent
		}
		if name == winDLL {
			h := sha256.New()
			if n, err := io.Copy(h, io.LimitReader(f, 8<<20)); err != nil || n == 8<<20 || hex.EncodeToString(h.Sum(nil)) != hash {
				return nil, ErrComponent
			}
		}
		signer, err := winSigner(f)
		if err != nil || (name == winHelper && publisher != signer) {
			return nil, ErrComponent
		}
		if name == winDesktop {
			publisher = signer
		}
	}
	ok = true
	return b, nil
}

var (
	winTrust    = windows.NewLazySystemDLL("wintrust.dll")
	winProvider = winTrust.NewProc("WTHelperProvDataFromStateData")
	winChain    = winTrust.NewProc("WTHelperGetProvSignerFromChain")
	winLeaf     = winTrust.NewProc("WTHelperGetProvCertFromChain")
)

// Compare the verified leaf certificates, not version strings or publisher
// display names. Never open trust UI or fetch URLs from the elevated process.
func winSigner(f *os.File) (id [32]byte, err error) {
	file := windows.WinTrustFileInfo{
		Size:     uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})),
		FilePath: windows.StringToUTF16Ptr(f.Name()), File: windows.Handle(f.Fd()),
	}
	data := windows.WinTrustData{
		Size:     uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice: windows.WTD_UI_NONE, UnionChoice: windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		ProvFlags:                       windows.WTD_CACHE_ONLY_URL_RETRIEVAL | windows.WTD_DISABLE_MD2_MD4,
	}
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	}()
	if err != nil || data.StateData == 0 || winProvider.Find() != nil || winChain.Find() != nil || winLeaf.Find() != nil {
		return id, ErrComponent
	}
	provider, _, _ := winProvider.Call(uintptr(data.StateData))
	if provider == 0 {
		return id, ErrComponent
	}
	signer, _, _ := winChain.Call(provider, 0, 0, 0)
	if signer == 0 {
		return id, ErrComponent
	}
	leaf, _, _ := winLeaf.Call(signer, 0)
	// CRYPT_PROVIDER_CERT prefix. The provider owns the cert until CLOSE.
	var cert struct {
		size uint32
		ctx  *windows.CertContext
	}
	if leaf == 0 || windows.ReadProcessMemory(windows.CurrentProcess(), leaf, (*byte)(unsafe.Pointer(&cert)), unsafe.Sizeof(cert), nil) != nil ||
		cert.size < uint32(unsafe.Sizeof(cert)) || cert.ctx == nil || cert.ctx.EncodedCert == nil || cert.ctx.Length == 0 {
		return id, ErrComponent
	}
	return sha256.Sum256(unsafe.Slice(cert.ctx.EncodedCert, cert.ctx.Length)), nil
}
