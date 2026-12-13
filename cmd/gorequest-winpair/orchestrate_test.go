package main

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectSignCommandKeepsOtherFields(t *testing.T) {
	in := []byte(`{
  "name": "GoRequest",
  "version": "0.1.0",
  "out": "bin/release",
  "windows": {"displayName": "GoRequest"}
}
`)
	out, err := injectSignCommand(in, `"C:\tool\winpair.exe" sign %1`)
	if err != nil {
		t.Fatal(err)
	}
	var before, after map[string]json.RawMessage
	if err := json.Unmarshal(in, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &after); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"name", "version", "out"} {
		if string(before[key]) != string(after[key]) {
			t.Fatalf("%s changed: %s -> %s", key, before[key], after[key])
		}
	}
	var windows struct {
		DisplayName string `json:"displayName"`
		SignCommand string `json:"signCommand"`
	}
	if err := json.Unmarshal(after["windows"], &windows); err != nil {
		t.Fatal(err)
	}
	if windows.DisplayName != "GoRequest" || windows.SignCommand != `"C:\tool\winpair.exe" sign %1` {
		t.Fatalf("windows = %+v", windows)
	}
}

func TestExistingSigningIsRefused(t *testing.T) {
	for _, config := range []string{
		`{"windows": {"certificate": "release.pfx"}}`,
		`{"windows": {"signCommand": "signtool sign %1"}}`,
	} {
		if err := checkNoExistingSigning([]byte(config)); err == nil {
			t.Fatalf("existing signing accepted: %s", config)
		}
	}
	if err := checkNoExistingSigning([]byte(`{"windows": {"displayName": "GoRequest"}}`)); err != nil {
		t.Fatalf("plain config refused: %v", err)
	}
}

func TestSignCommandLine(t *testing.T) {
	tool := filepath.Join(t.TempDir(), "gorequest-winpair.exe")
	command, err := signCommandLine(tool)
	if err != nil {
		t.Fatal(err)
	}
	if command != `"`+tool+`" sign %1` {
		t.Fatalf("command = %q", command)
	}
	if _, err := signCommandLine(filepath.Join(t.TempDir(), "100%tool.exe")); err == nil {
		t.Fatal("path with % accepted")
	}
	if _, err := signCommandLine("relative/tool.exe"); err == nil {
		t.Fatal("relative tool accepted")
	}
}

func TestPairSourceParses(t *testing.T) {
	pub := make([]byte, 32)
	for i := range pub {
		pub[i] = byte(i)
	}
	source := pairSource(pub)
	if _, err := parser.ParseFile(token.NewFileSet(), "zz_gr60_pair_windows.go", source, 0); err != nil {
		t.Fatalf("generated source: %v", err)
	}
	if !strings.Contains(string(source), "//go:build windows") ||
		!strings.Contains(string(source), "winPairPublicKey = []byte{") {
		t.Fatalf("generated source lacks build tag or key assignment:\n%s", source)
	}
}

func TestReleaseDir(t *testing.T) {
	root := t.TempDir()
	dir, err := releaseDir([]byte(`{"out": "bin/release"}`), root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "bin", "release", "windows-amd64"); dir != want {
		t.Fatalf("release dir = %q, want %q", dir, want)
	}
	dir, err = releaseDir([]byte(`{}`), root, 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "dist", "windows-arm64"); dir != want {
		t.Fatalf("default release dir = %q, want %q", dir, want)
	}
}

func TestCheckOutsideRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	mustMkdir(t, root)
	inside := filepath.Join(root, "tmp")
	mustMkdir(t, inside)
	outside := filepath.Join(base, "temp")
	mustMkdir(t, outside)
	if err := checkOutsideRoot(root, inside); err == nil {
		t.Fatal("inside directory accepted")
	}
	if err := checkOutsideRoot(root, root); err == nil {
		t.Fatal("root itself accepted")
	}
	if err := checkOutsideRoot(root, outside); err != nil {
		t.Fatalf("sibling directory refused: %v", err)
	}
	sibling := filepath.Join(base, "repo2")
	mustMkdir(t, sibling)
	if err := checkOutsideRoot(root, sibling); err != nil {
		t.Fatalf("prefix-sibling refused: %v", err)
	}
	if err := checkOutsideRoot(root, filepath.Join(base, "missing")); err == nil {
		t.Fatal("unresolvable directory accepted")
	}
}

func TestCheckOutsideRootRejectsAliasIntoRepo(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	mustMkdir(t, root)
	sub := filepath.Join(root, "sub")
	mustMkdir(t, sub)
	aliasDir := filepath.Join(base, "aliases")
	mustMkdir(t, aliasDir)
	for name, target := range map[string]string{"root": root, "sub": sub} {
		alias := filepath.Join(aliasDir, name)
		if err := os.Symlink(target, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := checkOutsideRoot(root, alias); err == nil {
			t.Fatalf("alias %q into the repository accepted", name)
		}
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestCleanupSealOrderAndErrorJoin(t *testing.T) {
	first := errors.New("restore failed")
	c := &cleanup{}
	var calls []string
	if err := c.add("first", func() error { calls = append(calls, "first"); return first }); err != nil {
		t.Fatal(err)
	}
	if err := c.add("second", func() error { calls = append(calls, "second"); return nil }); err != nil {
		t.Fatal(err)
	}
	c.seal()
	if err := c.add("late", func() error { return nil }); err == nil {
		t.Fatal("registration after seal accepted")
	}
	if err := c.run(); !errors.Is(err, first) {
		t.Fatalf("cleanup error = %v, want %v", err, first)
	}
	if strings.Join(calls, ",") != "second,first" {
		t.Fatalf("cleanup order = %v, want newest first", calls)
	}
	if err := c.run(); !errors.Is(err, first) {
		t.Fatalf("second run = %v, want the stored error", err)
	}
}

func TestCleanupFailureBlocksResult(t *testing.T) {
	cleanupErr := errors.New("seed removal failed")
	c := &cleanup{}
	if err := c.add("seed", func() error { return cleanupErr }); err != nil {
		t.Fatal(err)
	}
	c.seal()
	if err := finishCleanup(c, nil); !errors.Is(err, cleanupErr) {
		t.Fatalf("cleanup-only failure = %v, want %v", err, cleanupErr)
	}
	c2 := &cleanup{}
	if err := c2.add("seed", func() error { return cleanupErr }); err != nil {
		t.Fatal(err)
	}
	c2.seal()
	buildErr := errors.New("build failed")
	err := finishCleanup(c2, buildErr)
	if !errors.Is(err, buildErr) || !errors.Is(err, cleanupErr) {
		t.Fatalf("joined failure = %v, want both build and cleanup errors", err)
	}
}

func TestPrivateTempDir(t *testing.T) {
	dir, err := privateTempDir("gr60-winpair-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("private temp dir = %v, %v", info, err)
	}
	if !strings.HasPrefix(filepath.Base(dir), "gr60-winpair-test-") {
		t.Fatalf("private temp dir name = %q", filepath.Base(dir))
	}
}
