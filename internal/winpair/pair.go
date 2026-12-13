// Package winpair implements the GR60 paired signature used by Windows
// release builds that carry no Authenticode certificate.
//
// Both paired executables (the desktop application and the TUN helper) get
// a fixed 76-byte tail appended to their original PE bytes. The tail holds
// the format magic and version, the role, the architecture and an Ed25519
// signature over a domain-separated digest of everything before the tail.
// The verifier trusts the public key compiled into the running executable,
// never a checksum from the same directory, an environment switch or a file
// name. A pairing signature binds the two executables of one packaging run
// and detects replacement, tampering or mixing; it proves nothing about the
// publisher and is not a substitute for Authenticode.
package winpair

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
)

const (
	// Magic starts every pairing tail. A PE image without this tail at its
	// end carries no pairing signature.
	Magic = "GR60PAIR"
	// Version is the only pairing format this implementation writes and
	// accepts.
	Version uint16 = 1
	// SignatureSize is the Ed25519 signature length in the tail.
	SignatureSize = ed25519.SignatureSize
	// RoleSize and ArchSize are one byte each.
	// TailSize is the fixed tail length: magic, version, role, architecture,
	// signature.
	TailSize = len(Magic) + 2 + 1 + 1 + SignatureSize
	// MaxFileSize bounds both reading and signing. Release executables are
	// well below it; anything larger is not a file this format handles.
	MaxFileSize = 256 << 20
)

// domain separates pairing inputs from any other use of the same key. It is
// not secret material.
const domain = "GoRequest-winpair-v1\x00"

// Role identifies which half of the pair a signature was made for. A
// desktop signature never verifies for the helper or the other way around.
type Role uint8

const (
	RoleDesktop Role = 1
	RoleHelper  Role = 2
)

func (r Role) String() string {
	switch r {
	case RoleDesktop:
		return "desktop"
	case RoleHelper:
		return "helper"
	}
	return "unknown"
}

// ParseRole accepts the fixed names used by the packaging tool.
func ParseRole(s string) (Role, error) {
	switch s {
	case "desktop":
		return RoleDesktop, nil
	case "helper":
		return RoleHelper, nil
	}
	return 0, errors.New("winpair: role must be desktop or helper")
}

// Arch identifies the PE architecture a signature was made for.
type Arch uint8

const (
	ArchAMD64 Arch = 1
	ArchARM64 Arch = 2
)

func (a Arch) String() string {
	switch a {
	case ArchAMD64:
		return "amd64"
	case ArchARM64:
		return "arm64"
	}
	return "unknown"
}

// ParseArch accepts the fixed GOARCH names used by the release matrix.
func ParseArch(s string) (Arch, error) {
	switch s {
	case "amd64":
		return ArchAMD64, nil
	case "arm64":
		return ArchARM64, nil
	}
	return 0, errors.New("winpair: arch must be amd64 or arm64")
}

func (a Arch) machine() uint16 {
	switch a {
	case ArchAMD64:
		return 0x8664 // IMAGE_FILE_MACHINE_AMD64
	case ArchARM64:
		return 0xaa64 // IMAGE_FILE_MACHINE_ARM64
	}
	return 0
}

var (
	// ErrNotPE means the file is not a PE32+ image.
	ErrNotPE = errors.New("winpair: not a PE32+ image")
	// ErrBadMachine means the PE machine does not match the architecture.
	ErrBadMachine = errors.New("winpair: PE machine does not match the signature architecture")
	// ErrTooLarge means the file exceeds MaxFileSize.
	ErrTooLarge = errors.New("winpair: file exceeds the supported size")
	// ErrTooSmall means the file cannot hold both a PE image and a tail.
	ErrTooSmall = errors.New("winpair: file is too small")
	// ErrNoSignature means no pairing tail is present.
	ErrNoSignature = errors.New("winpair: no pairing signature")
	// ErrBadVersion means the tail has an unsupported format version.
	ErrBadVersion = errors.New("winpair: unsupported pairing signature version")
	// ErrBadRole means the tail was signed for the other role.
	ErrBadRole = errors.New("winpair: pairing signature was made for another role")
	// ErrBadArch means the tail was signed for the other architecture.
	ErrBadArch = errors.New("winpair: pairing signature was made for another architecture")
	// ErrDuplicate means the file carries more than one pairing tail.
	ErrDuplicate = errors.New("winpair: file carries more than one pairing signature")
	// ErrAlreadySigned means SignFile was asked to sign a signed file.
	ErrAlreadySigned = errors.New("winpair: file already carries a pairing signature")
	// ErrNoKey means the public or private key is missing or malformed.
	ErrNoKey = errors.New("winpair: pairing key missing")
	// ErrBadSignature means the Ed25519 verification failed.
	ErrBadSignature = errors.New("winpair: pairing signature verification failed")
	// ErrAuthenticode means the image carries an Authenticode certificate
	// table; the pairing format never touches such an image.
	ErrAuthenticode = errors.New("winpair: image carries an Authenticode signature table")
	// ErrCorrupt means a PE header or tail could not be parsed exactly.
	ErrCorrupt = errors.New("winpair: malformed PE image or pairing signature")
)

type peInfo struct {
	machine  uint16
	optSize  uint16
	dirs     uint32
	certOff  uint32
	certSize uint32
}

// readPE parses exactly the PE fields this format needs. Every read is
// bounded by the caller-provided size and the header offsets stay inside a
// small fixed window before the optional header is read.
func readPE(r io.ReaderAt, size int64) (peInfo, error) {
	var info peInfo
	var dos [64]byte
	if size < int64(len(dos)) {
		return info, ErrNotPE
	}
	if _, err := r.ReadAt(dos[:], 0); err != nil || string(dos[:2]) != "MZ" {
		return info, ErrNotPE
	}
	lfanew := int64(binary.LittleEndian.Uint32(dos[0x3c:]))
	if lfanew < int64(len(dos)) || lfanew > size-24 || lfanew > 1<<20 {
		return info, ErrNotPE
	}
	var hdr [24]byte
	if _, err := r.ReadAt(hdr[:], lfanew); err != nil || string(hdr[:4]) != "PE\x00\x00" {
		return info, ErrNotPE
	}
	info.machine = binary.LittleEndian.Uint16(hdr[4:])
	info.optSize = binary.LittleEndian.Uint16(hdr[20:])
	optOff := lfanew + 24
	if info.optSize < 2 || int64(info.optSize) > size-optOff {
		return info, ErrNotPE
	}
	var magic [2]byte
	if _, err := r.ReadAt(magic[:], optOff); err != nil || binary.LittleEndian.Uint16(magic[:]) != 0x20b {
		return info, ErrNotPE
	}
	if info.optSize < 112 {
		return info, nil
	}
	var count [4]byte
	if _, err := r.ReadAt(count[:], optOff+108); err != nil {
		return info, ErrCorrupt
	}
	info.dirs = binary.LittleEndian.Uint32(count[:])
	if info.dirs <= 4 {
		return info, nil
	}
	if info.optSize < 152 {
		// The optional header advertises data directories it cannot hold.
		return info, ErrCorrupt
	}
	var entry [8]byte
	if _, err := r.ReadAt(entry[:], optOff+112+4*8); err != nil {
		return info, ErrCorrupt
	}
	info.certOff = binary.LittleEndian.Uint32(entry[:4])
	info.certSize = binary.LittleEndian.Uint32(entry[4:])
	return info, nil
}

// CheckImage reports whether r is a PE32+ image for arch.
func CheckImage(r io.ReaderAt, size int64, arch Arch) error {
	if size >= MaxFileSize {
		return ErrTooLarge
	}
	info, err := readPE(r, size)
	if err != nil {
		return err
	}
	if arch.machine() == 0 {
		return ErrBadArch
	}
	if info.machine != arch.machine() {
		return ErrBadMachine
	}
	return nil
}

// ImageArch returns the architecture of a PE32+ image.
func ImageArch(r io.ReaderAt, size int64) (Arch, error) {
	info, err := readPE(r, size)
	if err != nil {
		return 0, err
	}
	switch info.machine {
	case 0x8664:
		return ArchAMD64, nil
	case 0xaa64:
		return ArchARM64, nil
	}
	return 0, ErrBadMachine
}

// HasAuthenticode reports whether the PE image carries a certificate table
// entry. Both a non-zero offset and a non-zero size count as present so a
// malformed table fails closed; readers must treat an error as fatal.
func HasAuthenticode(r io.ReaderAt, size int64) (bool, error) {
	info, err := readPE(r, size)
	if err != nil {
		return false, err
	}
	return info.certOff != 0 || info.certSize != 0, nil
}

// Tail is a parsed pairing tail. Signature is only meaningful after Verify
// accepted it.
type Tail struct {
	Version   uint16
	Role      Role
	Arch      Arch
	Signature [SignatureSize]byte
}

func encodeTail(role Role, arch Arch, sig []byte) [TailSize]byte {
	var out [TailSize]byte
	copy(out[:len(Magic)], Magic)
	binary.LittleEndian.PutUint16(out[len(Magic):len(Magic)+2], Version)
	out[len(Magic)+2] = byte(role)
	out[len(Magic)+3] = byte(arch)
	copy(out[len(Magic)+4:], sig)
	return out
}

// ReadTail returns the tail at the end of the file, and whether one is
// present. A missing magic is not an error; a truncated or unreadable tail
// is.
func ReadTail(r io.ReaderAt, size int64) (Tail, bool, error) {
	var tail Tail
	if size < int64(TailSize) {
		return tail, false, nil
	}
	var raw [TailSize]byte
	if _, err := r.ReadAt(raw[:], size-int64(TailSize)); err != nil {
		return tail, false, ErrCorrupt
	}
	if string(raw[:len(Magic)]) != Magic {
		return tail, false, nil
	}
	tail.Version = binary.LittleEndian.Uint16(raw[len(Magic) : len(Magic)+2])
	tail.Role = Role(raw[len(Magic)+2])
	tail.Arch = Arch(raw[len(Magic)+3])
	copy(tail.Signature[:], raw[len(Magic)+4:])
	return tail, true, nil
}

// hasInnerTail reports whether the prefix already ends in a version 1 tail,
// which would make a new signature a duplicate even though ReadTail at the
// current end of file sees nothing.
func hasInnerTail(r io.ReaderAt, prefix int64) (bool, error) {
	if prefix < int64(TailSize) {
		return false, nil
	}
	var raw [len(Magic) + 2]byte
	if _, err := r.ReadAt(raw[:], prefix-int64(TailSize)); err != nil {
		return false, ErrCorrupt
	}
	return string(raw[:len(Magic)]) == Magic && binary.LittleEndian.Uint16(raw[len(Magic):]) == Version, nil
}

func hashPrefix(r io.ReaderAt, n int64) ([32]byte, error) {
	var digest [32]byte
	if n <= 0 || n > MaxFileSize {
		return digest, ErrCorrupt
	}
	h := sha256.New()
	written, err := io.Copy(h, io.NewSectionReader(r, 0, n))
	if err != nil || written != n {
		return digest, ErrCorrupt
	}
	copy(digest[:], h.Sum(nil))
	return digest, nil
}

// message builds the domain-separated signed input: a fixed label, the
// role, the architecture, the prefix length and the SHA-256 of every byte
// before the tail.
func message(role Role, arch Arch, prefixLen int64, digest [32]byte) []byte {
	h := sha256.New()
	h.Write([]byte(domain))
	h.Write([]byte{byte(role), byte(arch)})
	var n [8]byte
	binary.LittleEndian.PutUint64(n[:], uint64(prefixLen))
	h.Write(n[:])
	h.Write(digest[:])
	return h.Sum(nil)
}

// SignFile appends one pairing tail to path. It refuses non-PE images, a
// machine mismatch, Authenticode-signed images, files that already carry a
// pairing tail and files outside the size bound.
func SignFile(path string, role Role, arch Arch, key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize {
		return ErrNoKey
	}
	if role != RoleDesktop && role != RoleHelper {
		return ErrBadRole
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	if size >= MaxFileSize {
		return ErrTooLarge
	}
	if size < int64(TailSize) {
		return ErrTooSmall
	}
	if err := CheckImage(f, size, arch); err != nil {
		return err
	}
	if auth, err := HasAuthenticode(f, size); err != nil {
		return err
	} else if auth {
		return ErrAuthenticode
	}
	if _, present, err := ReadTail(f, size); err != nil {
		return err
	} else if present {
		return ErrAlreadySigned
	}
	if dup, err := hasInnerTail(f, size); err != nil {
		return err
	} else if dup {
		return ErrDuplicate
	}
	digest, err := hashPrefix(f, size)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(key, message(role, arch, size, digest))
	tail := encodeTail(role, arch, sig)
	if err := f.Close(); err != nil {
		closed = true
		return err
	}
	closed = true
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	n, werr := w.Write(tail[:])
	cerr := w.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	if n != len(tail) {
		return ErrCorrupt
	}
	return nil
}

// Verify checks one pairing signature using only the public key, the fixed
// role and the fixed architecture. It never consults a file name, a
// directory checksum or an environment switch.
func Verify(r io.ReaderAt, size int64, pub ed25519.PublicKey, role Role, arch Arch) error {
	if len(pub) != ed25519.PublicKeySize {
		return ErrNoKey
	}
	if size >= MaxFileSize {
		return ErrTooLarge
	}
	if size < int64(TailSize) {
		return ErrNoSignature
	}
	if err := CheckImage(r, size, arch); err != nil {
		return err
	}
	tail, present, err := ReadTail(r, size)
	if err != nil {
		return err
	}
	if !present {
		return ErrNoSignature
	}
	if tail.Version != Version {
		return ErrBadVersion
	}
	if tail.Role != role {
		return ErrBadRole
	}
	if tail.Arch != arch {
		return ErrBadArch
	}
	prefix := size - int64(TailSize)
	if dup, err := hasInnerTail(r, prefix); err != nil {
		return err
	} else if dup {
		return ErrDuplicate
	}
	digest, err := hashPrefix(r, prefix)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, message(role, arch, prefix, digest), tail.Signature[:]) {
		return ErrBadSignature
	}
	return nil
}
