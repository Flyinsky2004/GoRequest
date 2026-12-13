package main

import (
	"encoding/json"
	"go/parser"
	"go/token"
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
	root := filepath.Join(t.TempDir(), "repo")
	if err := checkOutsideRoot(root, filepath.Join(root, "tmp")); err == nil {
		t.Fatal("inside directory accepted")
	}
	if err := checkOutsideRoot(root, root); err == nil {
		t.Fatal("root itself accepted")
	}
	if err := checkOutsideRoot(root, filepath.Join(filepath.Dir(root), "temp")); err != nil {
		t.Fatalf("sibling directory refused: %v", err)
	}
	if err := checkOutsideRoot("/repo", "/repo2"); err != nil {
		t.Fatalf("prefix-sibling refused: %v", err)
	}
}
