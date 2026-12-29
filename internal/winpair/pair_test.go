package winpair

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const (
	machineAMD64 = 0x8664
	machineARM64 = 0xaa64
)

// testPE renders a minimal PE32+ image with no sections beyond the headers.
// Only the fields the pairing format reads are meaningful.
func testPE(t *testing.T, machine uint16, certOff, certSize uint32) []byte {
	t.Helper()
	const peOff = 0x40
	const optSize = 0xf0
	data := make([]byte, peOff+24+optSize+128)
	copy(data[:2], "MZ")
	binary.LittleEndian.PutUint32(data[0x3c:], peOff)
	copy(data[peOff:peOff+4], "PE\x00\x00")
	binary.LittleEndian.PutUint16(data[peOff+4:], machine)
	binary.LittleEndian.PutUint16(data[peOff+6:], 1) // one section
	binary.LittleEndian.PutUint16(data[peOff+20:], optSize)
	opt := peOff + 24
	binary.LittleEndian.PutUint16(data[opt:], 0x20b) // PE32+
	binary.LittleEndian.PutUint32(data[opt+108:], 16)
	const securityDir = 112 + 4*8
	binary.LittleEndian.PutUint32(data[opt+securityDir:], certOff)
	binary.LittleEndian.PutUint32(data[opt+securityDir+4:], certSize)
	return data
}

func writeImage(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "image.exe")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func verifyPath(path string, pub ed25519.PublicKey, role Role, arch Arch) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return Verify(f, st.Size(), pub, role, arch)
}

func TestPairRoundTrip(t *testing.T) {
	pub, priv := newKey(t)
	desktop := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(desktop, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatalf("sign desktop: %v", err)
	}
	if err := verifyPath(desktop, pub, RoleDesktop, ArchAMD64); err != nil {
		t.Fatalf("verify desktop: %v", err)
	}
	helper := writeImage(t, testPE(t, machineARM64, 0, 0))
	if err := SignFile(helper, RoleHelper, ArchARM64, priv); err != nil {
		t.Fatalf("sign helper: %v", err)
	}
	if err := verifyPath(helper, pub, RoleHelper, ArchARM64); err != nil {
		t.Fatalf("verify helper: %v", err)
	}
}

func TestPairRejectsAnotherBatch(t *testing.T) {
	_, priv := newKey(t)
	otherPub, _ := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, otherPub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("another batch: got %v, want %v", err, ErrBadSignature)
	}
}

func TestPairRejectsWrongRoleAndArch(t *testing.T) {
	pub, priv := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, pub, RoleHelper, ArchAMD64); !errors.Is(err, ErrBadRole) {
		t.Fatalf("wrong role: got %v, want %v", err, ErrBadRole)
	}
	// Verify checks the PE machine before the tail, so asking for an arm64
	// signature on an amd64 image fails on the machine first.
	if err := verifyPath(path, pub, RoleDesktop, ArchARM64); !errors.Is(err, ErrBadMachine) {
		t.Fatalf("wrong machine: got %v, want %v", err, ErrBadMachine)
	}
	// The tail-architecture branch is only reachable with a matching PE
	// machine. Flip the arch byte inside the appended tail: the machine check
	// still passes and Verify must reject the tail as the other architecture.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-TailSize+len(Magic)+3] = byte(ArchARM64)
	mismatched := writeImage(t, data)
	if err := verifyPath(mismatched, pub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrBadArch) {
		t.Fatalf("wrong tail arch: got %v, want %v", err, ErrBadArch)
	}
}

func TestPairRejectsTruncation(t *testing.T) {
	pub, priv := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data[:len(data)-10], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, pub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrNoSignature) {
		t.Fatalf("truncated tail: got %v, want %v", err, ErrNoSignature)
	}
	if err := os.WriteFile(path, data[:TailSize-1], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, pub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrNoSignature) {
		t.Fatalf("short file: got %v, want %v", err, ErrNoSignature)
	}
}

func TestPairRejectsTampering(t *testing.T) {
	pub, priv := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[0x100] ^= 0xff
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, pub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered prefix: got %v, want %v", err, ErrBadSignature)
	}
}

func TestPairRejectsPartialSignature(t *testing.T) {
	pub, priv := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(data) - 8; i < len(data); i++ {
		data[i] = 0
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, pub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("partial signature: got %v, want %v", err, ErrBadSignature)
	}
}

func TestPairRejectsEmptyKey(t *testing.T) {
	_, priv := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, nil, RoleDesktop, ArchAMD64); !errors.Is(err, ErrNoKey) {
		t.Fatalf("empty public key: got %v, want %v", err, ErrNoKey)
	}
	other := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(other, RoleDesktop, ArchAMD64, nil); !errors.Is(err, ErrNoKey) {
		t.Fatalf("empty private key: got %v, want %v", err, ErrNoKey)
	}
}

func TestPairRejectsAuthenticodeImage(t *testing.T) {
	_, priv := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0x200, 16))
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if auth, err := HasAuthenticode(f, 456); err != nil || !auth {
		t.Fatalf("HasAuthenticode = %v, %v", auth, err)
	}
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); !errors.Is(err, ErrAuthenticode) {
		t.Fatalf("signed image: got %v, want %v", err, ErrAuthenticode)
	}
}

func TestPairRejectsDuplicateAndAlignment(t *testing.T) {
	pub, priv := newKey(t)
	path := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); err != nil {
		t.Fatal(err)
	}
	if err := SignFile(path, RoleDesktop, ArchAMD64, priv); !errors.Is(err, ErrAlreadySigned) {
		t.Fatalf("second sign: got %v, want %v", err, ErrAlreadySigned)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tail := append([]byte(nil), data[len(data)-TailSize:]...)
	if err := os.WriteFile(path, append(data, tail...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyPath(path, pub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate tail: got %v, want %v", err, ErrDuplicate)
	}
}

func TestPairRejectsMachineMismatchAndNonPE(t *testing.T) {
	pub, priv := newKey(t)
	amd := writeImage(t, testPE(t, machineAMD64, 0, 0))
	if err := SignFile(amd, RoleDesktop, ArchARM64, priv); !errors.Is(err, ErrBadMachine) {
		t.Fatalf("machine mismatch: got %v, want %v", err, ErrBadMachine)
	}
	plain := writeImage(t, make([]byte, 256))
	if err := SignFile(plain, RoleDesktop, ArchAMD64, priv); !errors.Is(err, ErrNotPE) {
		t.Fatalf("non-PE sign: got %v, want %v", err, ErrNotPE)
	}
	if err := verifyPath(plain, pub, RoleDesktop, ArchAMD64); !errors.Is(err, ErrNotPE) {
		t.Fatalf("non-PE verify: got %v, want %v", err, ErrNotPE)
	}
}

func TestPairRejectsMalformedOptionalHeader(t *testing.T) {
	data := testPE(t, machineAMD64, 0, 0)
	const peOff = 0x40
	binary.LittleEndian.PutUint16(data[peOff+20:], 120) // directories do not fit
	if _, err := ImageArch(bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("malformed header: got %v, want %v", err, ErrCorrupt)
	}
}

func TestRoleAndArchParsing(t *testing.T) {
	for _, tc := range []struct {
		role string
		want Role
		ok   bool
	}{
		{"desktop", RoleDesktop, true},
		{"helper", RoleHelper, true},
		{"installer", 0, false},
		{"", 0, false},
	} {
		got, err := ParseRole(tc.role)
		if (err == nil) != tc.ok || (tc.ok && got != tc.want) {
			t.Fatalf("ParseRole(%q) = %v, %v", tc.role, got, err)
		}
	}
	for _, tc := range []struct {
		arch string
		want Arch
		ok   bool
	}{
		{"amd64", ArchAMD64, true},
		{"arm64", ArchARM64, true},
		{"386", 0, false},
	} {
		got, err := ParseArch(tc.arch)
		if (err == nil) != tc.ok || (tc.ok && got != tc.want) {
			t.Fatalf("ParseArch(%q) = %v, %v", tc.arch, got, err)
		}
	}
}
