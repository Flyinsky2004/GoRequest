// Command gorequest-winpair signs and verifies the GR60 paired Windows
// release and orchestrates a Windows CI build that has no Authenticode
// certificate.
//
// It is a build tool, never shipped with the application:
//
//	gorequest-winpair sign <file>                 # invoked by windows.signCommand
//	gorequest-winpair verify --file <file> --role desktop|helper --arch amd64|arm64 --public-hex <hex>
//	gorequest-winpair orchestrate --platform windows --arch amd64|arm64
//
// The sign subcommand reads the one-time Ed25519 seed from the file named by
// GOREQUEST_WINPAIR_SEED_FILE. The seed file lives in an owner-only
// temporary directory outside the repository and is removed by orchestrate.
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gorequest/internal/winpair"
)

const (
	// seedEnv names the one-time private key file for the sign subcommand.
	seedEnv = "GOREQUEST_WINPAIR_SEED_FILE"
	// desktopName and helperName are the only files the sign subcommand
	// touches, by exact case-insensitive base name.
	desktopName = "GoRequest.exe"
	helperName  = "gorequest-tun-win.exe"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gorequest-winpair:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return errors.New("missing subcommand")
	}
	switch args[0] {
	case "sign":
		return runSign(args[1:])
	case "verify":
		return runVerify(args[1:])
	case "orchestrate":
		return runOrchestrate(args[1:])
	case "help", "-h", "-help", "--help":
		usage()
		return nil
	}
	usage()
	return fmt.Errorf("unknown subcommand %q", args[0])
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  gorequest-winpair sign <file>
  gorequest-winpair verify --file <file> --role desktop|helper --arch amd64|arm64 --public-hex <hex>
  gorequest-winpair orchestrate --platform windows --arch amd64|arm64 [--mygo <path>]
`)
}

// pairingRole returns the fixed role for a basename, or false for any other
// file. Installers, uninstallers and the official Wintun DLL are never
// pairing roles.
func pairingRole(base string) (winpair.Role, bool) {
	switch {
	case strings.EqualFold(base, desktopName):
		return winpair.RoleDesktop, true
	case strings.EqualFold(base, helperName):
		return winpair.RoleHelper, true
	}
	return 0, false
}

func runSign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("sign needs exactly one file")
	}
	path := fs.Arg(0)
	role, ok := pairingRole(filepath.Base(path))
	if !ok {
		// MyGo calls the same command for the installer, its uninstaller and
		// other images. Leave those untouched and never claim an operating
		// system signature for them.
		fmt.Fprintf(os.Stderr, "gorequest-winpair: %s is not a paired role; leaving it unsigned\n", filepath.Base(path))
		return nil
	}
	seedPath := os.Getenv(seedEnv)
	if seedPath == "" {
		return fmt.Errorf("%s is not set", seedEnv)
	}
	seed, err := readSeed(seedPath)
	if err != nil {
		return err
	}
	arch, err := imageArch(path)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if err := winpair.SignFile(path, role, arch, ed25519.NewKeyFromSeed(seed)); err != nil {
		return fmt.Errorf("sign %s: %w", filepath.Base(path), err)
	}
	fmt.Printf("gorequest-winpair: paired %s (%s/%s)\n", filepath.Base(path), role, arch)
	return nil
}

// readSeed reads exactly one Ed25519 seed. The file is created by
// orchestrate with owner-only permissions and removed after the build.
func readSeed(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read seed: %w", err)
	}
	if len(data) != ed25519.SeedSize {
		return nil, errors.New("seed file has the wrong length")
	}
	return data, nil
}

func imageArch(path string) (winpair.Arch, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return winpair.ImageArch(f, st.Size())
}

func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	file := fs.String("file", "", "PE image to verify")
	roleName := fs.String("role", "", "desktop or helper")
	archName := fs.String("arch", "", "amd64 or arm64")
	publicHex := fs.String("public-hex", "", "32-byte Ed25519 public key in hex")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *file == "" || *roleName == "" || *archName == "" || *publicHex == "" {
		return errors.New("verify needs --file, --role, --arch and --public-hex")
	}
	role, err := winpair.ParseRole(*roleName)
	if err != nil {
		return err
	}
	arch, err := winpair.ParseArch(*archName)
	if err != nil {
		return err
	}
	pub, err := hex.DecodeString(*publicHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("--public-hex must be 64 hex characters")
	}
	if err := verifyUnsignedPaired(*file, ed25519.PublicKey(pub), role, arch); err != nil {
		return err
	}
	fmt.Printf("gorequest-winpair: verified %s (%s/%s)\n", filepath.Base(*file), role, arch)
	return nil
}

// verifyUnsignedPaired requires the image to carry no Authenticode table
// and a valid pairing signature. A signed image is a packaging conflict,
// not something the pairing path may borrow trust from.
func verifyUnsignedPaired(path string, pub ed25519.PublicKey, role winpair.Role, arch winpair.Arch) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	auth, err := winpair.HasAuthenticode(f, st.Size())
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if auth {
		return fmt.Errorf("%s: carries an Authenticode signature table; paired builds must be unsigned", filepath.Base(path))
	}
	if err := winpair.Verify(f, st.Size(), pub, role, arch); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return nil
}

// hostIsWindows reports whether the CI packaging flow can run here. The
// verification subcommands stay usable on any host for inspection.
func hostIsWindows() bool { return runtime.GOOS == "windows" }
