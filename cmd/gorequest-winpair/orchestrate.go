package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"gorequest/internal/winpair"
)

// runOrchestrate wraps the Windows CI staging and MyGo packaging steps:
//
//  1. generate one Ed25519 pair for this packaging run,
//  2. inject the public key through the temporary generated capture file,
//  3. temporarily configure windows.signCommand in mygo.json,
//  4. stage the helper and build/package with mygo,
//  5. verify the final desktop and helper signatures with the public key,
//  6. restore mygo.json and remove the one-time files (also on failure).
//
// The private seed lives only in an owner-only private directory outside
// the repository and is never printed, stored in the tree, or placed on a
// command line. A signal only cancels the child context; cleanup runs once
// on the main path so a failed restore or removal fails the release.
func runOrchestrate(args []string) (err error) {
	fs := flag.NewFlagSet("orchestrate", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	platform := fs.String("platform", "windows", "target platform (windows only)")
	archName := fs.String("arch", "", "amd64 or arm64")
	mygoFlag := fs.String("mygo", "", "mygo executable (default: from PATH)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *archName == "" {
		return errors.New("orchestrate needs --arch amd64|arm64")
	}
	if *platform != "windows" {
		return fmt.Errorf("orchestrate packages Windows only, not %q", *platform)
	}
	arch, err := winpair.ParseArch(*archName)
	if err != nil {
		return err
	}
	if !hostIsWindows() {
		return errors.New("orchestrate must run on the Windows release runner")
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := checkProjectLayout(root); err != nil {
		return err
	}
	configPath := filepath.Join(root, "mygo.json")
	original, mode, err := readRegularFile(configPath)
	if err != nil {
		return err
	}
	if err := checkNoExistingSigning(original); err != nil {
		return err
	}
	mygo := *mygoFlag
	if mygo == "" {
		mygo, err = exec.LookPath("mygo")
		if err != nil {
			return fmt.Errorf("mygo is not on PATH (install it with go install): %w", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	clean := &cleanup{}
	defer func() { err = finishCleanup(clean, err) }()

	// The one-time seed file: an owner-only private directory outside the
	// repository, removed by the cleanup below.
	seedDir, err := privateTempDir("gr60-winpair-")
	if err != nil {
		return err
	}
	if err := checkOutsideRoot(root, seedDir); err != nil {
		// The directory is empty and was created by this run; only remove
		// that exact leaf, never resolve into the repository.
		os.Remove(seedDir)
		return err
	}
	if err := clean.add("seed directory", func() error { return os.RemoveAll(seedDir) }); err != nil {
		os.RemoveAll(seedDir)
		return err
	}
	seedPath := filepath.Join(seedDir, "seed")
	if err := os.WriteFile(seedPath, priv.Seed(), 0o600); err != nil {
		return err
	}

	// The generated capture file carries only the public key. It is created
	// exclusively and removed only while it still holds our exact bytes.
	zzPath := filepath.Join(root, "internal", "capture", "zz_gr60_pair_windows.go")
	zz := pairSource(pub)
	if err := writeExclusive(zzPath, zz, 0o644); err != nil {
		return fmt.Errorf("write public key file: %w", err)
	}
	if err := clean.add("generated public key file", func() error { return removeIfUnchanged(zzPath, zz) }); err != nil {
		return err
	}

	// Temporarily point windows.signCommand at this tool. The original bytes
	// are restored even when the build fails.
	tool, err := os.Executable()
	if err != nil {
		return err
	}
	command, err := signCommandLine(tool)
	if err != nil {
		return err
	}
	injected, err := injectSignCommand(original, command)
	if err != nil {
		return err
	}
	if err := replaceFile(configPath, injected, mode); err != nil {
		return fmt.Errorf("configure windows.signCommand: %w", err)
	}
	if err := clean.add("mygo.json", func() error {
		current, err := os.ReadFile(configPath)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, injected) {
			return fmt.Errorf("%s changed during the build; leaving it as is", configPath)
		}
		return replaceFile(configPath, original, mode)
	}); err != nil {
		return err
	}
	// No cleanup entry may be registered once child processes start; the
	// signal path only cancels their context.
	clean.seal()
	if err := ctx.Err(); err != nil {
		return err
	}

	fmt.Printf("gorequest-winpair: staging windows/%s\n", arch)
	if err := stageWindows(ctx, root, arch); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	fmt.Printf("gorequest-winpair: building windows/%s with %s\n", arch, mygo)
	build := exec.CommandContext(ctx, mygo, "build", "-platform", "windows/"+arch.String(), "-skip-notarize")
	build.Dir = root
	build.Env = append(os.Environ(), seedEnv+"="+seedPath)
	build.Stdout, build.Stderr, build.Stdin = os.Stdout, os.Stderr, os.Stdin
	if err := build.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("mygo build: %w", err)
	}

	outDir, err := releaseDir(original, root, arch)
	if err != nil {
		return err
	}
	for _, target := range []struct {
		name string
		role winpair.Role
	}{
		{desktopName, winpair.RoleDesktop},
		{helperName, winpair.RoleHelper},
	} {
		path := filepath.Join(outDir, target.name)
		if err := verifyUnsignedPaired(path, pub, target.role, arch); err != nil {
			return fmt.Errorf("post-build verification: %w", err)
		}
		fmt.Printf("gorequest-winpair: verified %s (%s/%s)\n", target.name, target.role, arch)
	}
	sum := sha256.Sum256(pub)
	fmt.Printf("gorequest-winpair: paired build public key sha256=%s\n", hex.EncodeToString(sum[:]))
	return nil
}

// checkProjectLayout refuses projects whose configuration this tool cannot
// inject into safely.
func checkProjectLayout(root string) error {
	if _, err := os.Stat(filepath.Join(root, "mygo.config.ts")); err == nil {
		return errors.New("mygo.config.ts cannot be configured temporarily; use mygo.json for the paired build")
	}
	info, err := os.Stat(filepath.Join(root, "internal", "capture"))
	if err != nil || !info.IsDir() {
		return errors.New("internal/capture is missing; run orchestrate from the repository root")
	}
	return nil
}

// checkNoExistingSigning keeps a configured enterprise signing path intact.
func checkNoExistingSigning(config []byte) error {
	var doc struct {
		Windows struct {
			Certificate string `json:"certificate"`
			SignCommand string `json:"signCommand"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(config, &doc); err != nil {
		return fmt.Errorf("mygo.json: %w", err)
	}
	if doc.Windows.Certificate != "" || doc.Windows.SignCommand != "" {
		return errors.New("mygo.json already configures Windows signing; refusing to replace that path with the paired build")
	}
	return nil
}

// signCommandLine builds the windows.signCommand value. MyGo substitutes
// the quoted file for %1 and runs the line through cmd /s /c.
func signCommandLine(tool string) (string, error) {
	if !filepath.IsAbs(tool) {
		return "", errors.New("tool path is not absolute")
	}
	if strings.ContainsAny(tool, "\"%\r\n") {
		return "", errors.New("tool path cannot be embedded in windows.signCommand")
	}
	return `"` + tool + `" sign %1`, nil
}

// injectSignCommand adds windows.signCommand while keeping every other
// field of mygo.json.
func injectSignCommand(original []byte, command string) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(original, &doc); err != nil {
		return nil, fmt.Errorf("mygo.json: %w", err)
	}
	if doc == nil {
		doc = map[string]json.RawMessage{}
	}
	windows := map[string]json.RawMessage{}
	if raw, ok := doc["windows"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &windows); err != nil {
			return nil, fmt.Errorf("mygo.json windows: %w", err)
		}
	}
	value, err := json.Marshal(command)
	if err != nil {
		return nil, err
	}
	windows["signCommand"] = value
	raw, err := json.Marshal(windows)
	if err != nil {
		return nil, err
	}
	doc["windows"] = raw
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// releaseDir returns <out>/windows-<arch>, following mygo.json's out field
// and MyGo's default of dist. An absolute out is used as is, like MyGo does.
func releaseDir(config []byte, root string, arch winpair.Arch) (string, error) {
	var doc struct {
		Out string `json:"out"`
	}
	if err := json.Unmarshal(config, &doc); err != nil {
		return "", fmt.Errorf("mygo.json: %w", err)
	}
	out := doc.Out
	if out == "" {
		out = "dist"
	}
	base := filepath.FromSlash(out)
	if !filepath.IsAbs(base) {
		base = filepath.Join(root, base)
	}
	return filepath.Join(base, "windows-"+arch.String()), nil
}

// pairSource renders the generated public key file. Ordinary source builds
// carry no key because this file does not exist in the repository.
func pairSource(pub ed25519.PublicKey) []byte {
	var b strings.Builder
	b.WriteString("//go:build windows\n\n")
	b.WriteString("// Code generated by gorequest-winpair for a paired packaging run. DO NOT COMMIT.\n\n")
	b.WriteString("package capture\n\n")
	b.WriteString("func init() {\n\twinPairPublicKey = []byte{")
	for i, c := range pub {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "0x%02x", c)
	}
	b.WriteString("}\n}\n")
	return []byte(b.String())
}

// stageWindows runs the shared staging script through bash. The script is
// sourced under the igncr guard the release workflow already uses on
// Windows so a CRLF checkout still parses.
func stageWindows(ctx context.Context, root string, arch winpair.Arch) error {
	script := filepath.Join(root, "scripts", "gr53-stage-capture.sh")
	if _, err := os.Stat(script); err != nil {
		return fmt.Errorf("staging script: %w", err)
	}
	cmd := exec.CommandContext(ctx, "bash", "-c", `set -o igncr 2>/dev/null || true; . "$0" "$@"`,
		"./scripts/gr53-stage-capture.sh", "stage", "--platform", "windows", "--arch", arch.String())
	cmd.Dir = root
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("stage windows/%s: %w", arch, err)
	}
	return nil
}

func readRegularFile(path string) ([]byte, fs.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	return data, info.Mode().Perm(), nil
}

// writeExclusive creates path only when it does not exist. A pre-existing
// file is never overwritten or claimed.
func writeExclusive(path string, data []byte, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// replaceFile writes data to a temporary sibling and renames it over path.
func replaceFile(path string, data []byte, mode fs.FileMode) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".gr60-"+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if f != nil {
			f.Close()
		}
		if err != nil {
			os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	f = nil
	return os.Rename(tmp, path)
}

// removeIfUnchanged removes path only while it still holds exactly data.
func removeIfUnchanged(path string, data []byte) error {
	current, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !bytes.Equal(current, data) {
		return fmt.Errorf("%s changed during the build; leaving it as is", path)
	}
	return os.Remove(path)
}

// checkOutsideRoot refuses a private directory that resolves inside the
// repository, including through a symlink or junction. Different volumes
// are determinably outside; a path whose containment cannot be decided is
// refused rather than allowed.
func checkOutsideRoot(root, dir string) error {
	rootReal, err := resolvePath(root)
	if err != nil {
		return err
	}
	dirReal, err := resolvePath(dir)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.VolumeName(rootReal), filepath.VolumeName(dirReal)) {
		return nil
	}
	rel, err := filepath.Rel(rootReal, dirReal)
	if err != nil {
		return fmt.Errorf("temporary directory containment is indeterminate: %w", err)
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return errors.New("temporary seed directory resolves inside the repository; refusing")
	}
	return nil
}

func resolvePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	return resolved, nil
}

// cleanup runs registered functions once, newest first. Registration is
// sealed before child processes start: the signal path only cancels their
// context, so nothing can register concurrently with a run.
type cleanup struct {
	mu     sync.Mutex
	sealed bool
	once   sync.Once
	label  []string
	fns    []func() error
	err    error
}

func (c *cleanup) add(label string, fn func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sealed {
		return errors.New("cleanup registration is closed")
	}
	c.label = append(c.label, label)
	c.fns = append(c.fns, fn)
	return nil
}

func (c *cleanup) seal() {
	c.mu.Lock()
	c.sealed = true
	c.mu.Unlock()
}

func (c *cleanup) run() error {
	c.once.Do(func() {
		c.mu.Lock()
		labels := append([]string(nil), c.label...)
		fns := append([]func() error(nil), c.fns...)
		c.label, c.fns = nil, nil
		c.mu.Unlock()
		for i := len(fns) - 1; i >= 0; i-- {
			if err := fns[i](); err != nil {
				fmt.Fprintf(os.Stderr, "gorequest-winpair: cleanup %s: %v\n", labels[i], err)
				if c.err == nil {
					c.err = err
				}
			}
		}
	})
	return c.err
}

// finishCleanup joins a cleanup failure into the result so the release
// stops when mygo.json, the generated key file or the seed cannot be
// restored or removed.
func finishCleanup(c *cleanup, err error) error {
	if cerr := c.run(); cerr != nil {
		return errors.Join(err, fmt.Errorf("cleanup: %w", cerr))
	}
	return err
}
