package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const testPCAPMagic = "gorequest-test-pcap-v1"

type testPCAPPayload struct {
	Magic   string         `json:"magic"`
	Packets []PacketRecord `json:"packets"`
}

// testPCAPWrite is a deterministic stand-in for the GR59-P PCAP codec so this
// card's tests pass both on the isolated branch (no pcap.go) and after merge.
func testPCAPWrite(w io.Writer, packets []PacketRecord) (int, error) {
	if err := json.NewEncoder(w).Encode(testPCAPPayload{Magic: testPCAPMagic, Packets: packets}); err != nil {
		return 0, err
	}
	return len(packets), nil
}

func testPCAPRead(r io.Reader, name string) (*CaptureArchive, error) {
	var payload testPCAPPayload
	if err := json.NewDecoder(r).Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPCAP, err)
	}
	if payload.Magic != testPCAPMagic {
		return nil, ErrInvalidPCAP
	}
	return &CaptureArchive{Name: name, Packets: payload.Packets}, nil
}

// withTestPCAP installs test codec hooks and restores whatever was registered
// before (nil on this branch, the real codec after merging GR59-P).
func withTestPCAP(t *testing.T) {
	t.Helper()
	prevWrite, prevRead := inspectHooks.writePCAP, inspectHooks.readPCAP
	inspectHooks.writePCAP = testPCAPWrite
	inspectHooks.readPCAP = testPCAPRead
	t.Cleanup(func() {
		inspectHooks.writePCAP = prevWrite
		inspectHooks.readPCAP = prevRead
	})
}

func newTestHistoryStore(t *testing.T) *localHistoryStore {
	t.Helper()
	raw, err := openLocalHistoryStore(filepath.Join(t.TempDir(), "capture-history"))
	if err != nil {
		t.Fatalf("openLocalHistoryStore: %v", err)
	}
	store, ok := raw.(*localHistoryStore)
	if !ok {
		t.Fatalf("openLocalHistoryStore returned %T", raw)
	}
	return store
}

func samplePackets() []PacketRecord {
	ts := time.Date(2026, 12, 13, 19, 15, 0, 0, time.UTC)
	return []PacketRecord{
		{
			Seq: 1, FlowID: 7, Timestamp: ts, Direction: DirUp,
			Src: "192.0.2.1:5000", Dst: "192.0.2.2:80", L4Proto: TCP, AppProto: AppHTTP,
			TotalLen: 60, CapturedLen: 4, Raw: []byte{1, 2, 3, 4}, Summary: "GET /",
		},
		{
			Seq: 2, FlowID: 7, Timestamp: ts.Add(time.Millisecond), Direction: DirDown,
			Src: "192.0.2.2:80", Dst: "192.0.2.1:5000", L4Proto: TCP, AppProto: AppHTTP,
			TotalLen: 80, CapturedLen: 5, Raw: []byte{5, 6, 7, 8, 9}, Summary: "200 OK",
		},
	}
}

var (
	historyIDPattern   = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)
	defaultNamePattern = regexp.MustCompile(`^capture-[0-9]{8}-[0-9]{6}$`)
	zeroReaderInstance = zeroReader{}
)

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func checkHistoryPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s permissions = %04o, want %04o", path, got, want)
	}
}

func TestLocalHistoryStoreRegistered(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "registered-history")
	store, err := OpenHistoryStore(dir)
	if err != nil {
		t.Fatalf("OpenHistoryStore: %v", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if store.Dir() != filepath.Clean(abs) {
		t.Errorf("Dir() = %q, want %q", store.Dir(), filepath.Clean(abs))
	}
}

func TestLocalHistoryStoreLifecycle(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)

	if !filepath.IsAbs(store.Dir()) {
		t.Fatalf("Dir() = %q, want an absolute path", store.Dir())
	}
	checkHistoryPerm(t, store.Dir(), 0o700)

	empty, err := store.List()
	if err != nil {
		t.Fatalf("List on empty store: %v", err)
	}
	if empty == nil {
		t.Fatal("List returned a nil slice for an empty store")
	}
	if len(empty) != 0 {
		t.Fatalf("List on empty store = %d entries, want 0", len(empty))
	}

	records := []Record{{ID: 7, Mode: ModeProxy, Protocol: HTTP}}
	entry, err := store.Save("  My Capture  ", ModeProxy, string(ScopeSingleIPv4), "saved", records, samplePackets())
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !historyIDPattern.MatchString(entry.ID) {
		t.Errorf("ID = %q, want YYYYMMDD-HHMMSS-<8 hex>", entry.ID)
	}
	if entry.Name != "My Capture" {
		t.Errorf("Name = %q, want trimmed %q", entry.Name, "My Capture")
	}
	if entry.Mode != ModeProxy || entry.Scope != string(ScopeSingleIPv4) || entry.Source != "saved" {
		t.Errorf("metadata = %+v", entry)
	}
	if entry.FlowCount != 1 || entry.PacketCount != 2 {
		t.Errorf("counts = flows %d packets %d, want 1/2", entry.FlowCount, entry.PacketCount)
	}
	if entry.FileSize <= 0 {
		t.Errorf("FileSize = %d, want > 0", entry.FileSize)
	}
	wantPath := filepath.Join(store.Dir(), entry.ID+".pcap")
	if entry.PCAPPath != wantPath {
		t.Errorf("PCAPPath = %q, want %q", entry.PCAPPath, wantPath)
	}
	checkHistoryPerm(t, entry.PCAPPath, 0o600)
	checkHistoryPerm(t, filepath.Join(store.Dir(), "index.json"), 0o600)

	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].ID != entry.ID || list[0].Name != "My Capture" {
		t.Fatalf("List = %+v, want the saved entry", list)
	}
	if list[0].PCAPPath != wantPath {
		t.Errorf("List PCAPPath = %q, want %q", list[0].PCAPPath, wantPath)
	}

	arc, got, err := store.Load(entry.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if arc.Name != "My Capture" {
		t.Errorf("archive Name = %q, want current display name", arc.Name)
	}
	if len(arc.Packets) != 2 || arc.Packets[0].Seq != 1 || !bytes.Equal(arc.Packets[1].Raw, []byte{5, 6, 7, 8, 9}) {
		t.Errorf("archive packets = %+v", arc.Packets)
	}
	if got.ID != entry.ID || got.Name != "My Capture" {
		t.Errorf("Load entry = %+v", got)
	}

	renamed, err := store.Rename(entry.ID, "  重命名 capture  ")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if renamed.Name != "重命名 capture" {
		t.Errorf("renamed Name = %q", renamed.Name)
	}
	arc, _, err = store.Load(entry.ID)
	if err != nil {
		t.Fatalf("Load after rename: %v", err)
	}
	if arc.Name != "重命名 capture" {
		t.Errorf("archive Name after rename = %q", arc.Name)
	}

	if err := store.Delete(entry.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(wantPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pcap still exists after Delete: %v", err)
	}
	if _, _, err := store.Load(entry.ID); !errors.Is(err, ErrHistoryNotFound) {
		t.Errorf("Load after Delete = %v, want ErrHistoryNotFound", err)
	}
	if err := store.Delete(entry.ID); !errors.Is(err, ErrHistoryNotFound) {
		t.Errorf("second Delete = %v, want ErrHistoryNotFound", err)
	}
	list, err = store.List()
	if err != nil {
		t.Fatalf("List after Delete: %v", err)
	}
	if list == nil || len(list) != 0 {
		t.Fatalf("List after Delete = %#v, want empty non-nil slice", list)
	}
	indexData, err := os.ReadFile(filepath.Join(store.Dir(), "index.json"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	if strings.TrimSpace(string(indexData)) != "[]" {
		t.Errorf("index after Delete = %q, want []", indexData)
	}
}

func TestLocalHistoryStoreDefaultNameAndValidation(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)

	if _, err := store.Save("no packets", ModeProxy, "", "saved", nil, nil); !errors.Is(err, errHistoryNoPackets) {
		t.Fatalf("Save without packets = %v, want errHistoryNoPackets", err)
	}
	if list, err := store.List(); err != nil || len(list) != 0 {
		t.Fatalf("rejected save left entries: %+v, %v", list, err)
	}

	for _, bad := range []string{
		strings.Repeat("b", historyNameMaxBytes+1),
		"bad\x00name",
		"line\nbreak",
		string([]byte{0xff, 0xfe}),
	} {
		if _, err := store.Save(bad, ModeProxy, "", "saved", nil, samplePackets()); err == nil {
			t.Errorf("Save accepted invalid name %q", bad)
		}
	}
	if list, err := store.List(); err != nil || len(list) != 0 {
		t.Fatalf("invalid names left entries: %+v, %v", list, err)
	}

	first, err := store.Save("", ModeProxy, "", "saved", nil, samplePackets())
	if err != nil {
		t.Fatalf("Save with empty name: %v", err)
	}
	if !defaultNamePattern.MatchString(first.Name) {
		t.Errorf("default Name = %q, want capture-YYYYMMDD-HHMMSS", first.Name)
	}
	second, err := store.Save("   ", ModeProxy, "", "saved", nil, samplePackets())
	if err != nil {
		t.Fatalf("Save with whitespace name: %v", err)
	}
	if !defaultNamePattern.MatchString(second.Name) {
		t.Errorf("default Name = %q, want capture-YYYYMMDD-HHMMSS", second.Name)
	}
	if first.ID == second.ID {
		t.Error("two saves reused the same ID")
	}
}

func TestLocalHistoryStoreRollsOffOldest(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)

	const extra = 3
	paths := make([]string, 0, MaxHistoryEntries+extra)
	for i := 0; i < MaxHistoryEntries+extra; i++ {
		entry, err := store.Save(fmt.Sprintf("entry-%02d", i), ModeProxy, "", "saved", nil, samplePackets())
		if err != nil {
			t.Fatalf("Save %d: %v", i, err)
		}
		paths = append(paths, entry.PCAPPath)
	}

	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != MaxHistoryEntries {
		t.Fatalf("List = %d entries, want %d", len(list), MaxHistoryEntries)
	}
	if list[0].Name != fmt.Sprintf("entry-%02d", MaxHistoryEntries+extra-1) {
		t.Errorf("newest = %q", list[0].Name)
	}
	if list[len(list)-1].Name != fmt.Sprintf("entry-%02d", extra) {
		t.Errorf("oldest kept = %q, want entry-%02d", list[len(list)-1].Name, extra)
	}
	for i := 1; i < len(list); i++ {
		if !list[i].CreatedAt.Before(list[i-1].CreatedAt) {
			t.Errorf("entries not sorted newest first at %d: %v then %v", i, list[i-1].CreatedAt, list[i].CreatedAt)
		}
	}
	for i := 0; i < extra; i++ {
		if _, err := os.Stat(paths[i]); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("evicted pcap %d still exists: %v", i, err)
		}
	}
	for i := extra; i < len(paths); i++ {
		if _, err := os.Stat(paths[i]); err != nil {
			t.Errorf("kept pcap %d missing: %v", i, err)
		}
	}
}

func TestLocalHistoryStoreRejectsOversizedSave(t *testing.T) {
	store := newTestHistoryStore(t)
	prevWrite, prevRead := inspectHooks.writePCAP, inspectHooks.readPCAP
	inspectHooks.writePCAP = func(w io.Writer, _ []PacketRecord) (int, error) {
		n, err := io.Copy(w, io.LimitReader(zeroReaderInstance, MaxHistoryFileBytes+1))
		return int(n), err
	}
	inspectHooks.readPCAP = testPCAPRead
	t.Cleanup(func() {
		inspectHooks.writePCAP = prevWrite
		inspectHooks.readPCAP = prevRead
	})

	if _, err := store.Save("oversized", ModeProxy, "", "saved", nil, samplePackets()); !errors.Is(err, errHistoryFileTooLarge) {
		t.Fatalf("Save oversized = %v, want errHistoryFileTooLarge", err)
	}
	list, err := store.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("oversized save left entries: %+v, %v", list, err)
	}
	leftovers, err := os.ReadDir(store.Dir())
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(leftovers) != 0 {
		names := make([]string, 0, len(leftovers))
		for _, item := range leftovers {
			names = append(names, item.Name())
		}
		t.Fatalf("oversized save left files behind: %v", names)
	}
}

func TestLocalHistoryStoreImport(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "external.pcap")
	if _, err := ExportPCAPFile(src, samplePackets()); err != nil {
		t.Fatalf("write source pcap: %v", err)
	}

	entry, err := store.ImportFile("", src, "imported")
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	if !defaultNamePattern.MatchString(entry.Name) {
		t.Errorf("imported default Name = %q", entry.Name)
	}
	if entry.Source != "imported" || entry.Mode != "" || entry.Scope != "" {
		t.Errorf("imported metadata = %+v", entry)
	}
	if entry.FlowCount != 1 || entry.PacketCount != 2 {
		t.Errorf("imported counts = flows %d packets %d, want 1/2", entry.FlowCount, entry.PacketCount)
	}
	if entry.FileSize <= 0 {
		t.Errorf("imported FileSize = %d", entry.FileSize)
	}
	copied, err := os.ReadFile(entry.PCAPPath)
	if err != nil {
		t.Fatalf("read copied pcap: %v", err)
	}
	original, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read source pcap: %v", err)
	}
	if !bytes.Equal(copied, original) {
		t.Error("imported copy differs from source")
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("source pcap was removed: %v", err)
	}
	if arc, _, err := store.Load(entry.ID); err != nil || len(arc.Packets) != 2 {
		t.Errorf("Load imported = %v, packets %d", err, len(arc.Packets))
	}

	if _, err := store.ImportFile("dir", srcDir, "imported"); err == nil {
		t.Error("ImportFile accepted a directory")
	}
	if _, err := store.ImportFile("missing", filepath.Join(srcDir, "missing.pcap"), "imported"); err == nil {
		t.Error("ImportFile accepted a missing source")
	}
	bad := filepath.Join(srcDir, "bad.pcap")
	if err := os.WriteFile(bad, []byte("not a pcap"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ImportFile("bad", bad, "imported"); !errors.Is(err, ErrInvalidPCAP) {
		t.Errorf("ImportFile invalid pcap = %v, want ErrInvalidPCAP", err)
	}
	big := filepath.Join(srcDir, "big.pcap")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxHistoryFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ImportFile("big", big, "imported"); !errors.Is(err, errHistoryFileTooLarge) {
		t.Errorf("ImportFile oversized = %v, want errHistoryFileTooLarge", err)
	}

	list, err := store.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("List after rejected imports = %+v, %v", list, err)
	}
}

func TestLocalHistoryStoreCorruptIndex(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)
	indexPath := filepath.Join(store.Dir(), "index.json")
	if err := os.WriteFile(indexPath, []byte("{this is not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := store.List(); err == nil || !errors.Is(err, ErrHistoryUnavailable) {
		t.Fatalf("List with corrupt index = %v, want ErrHistoryUnavailable", err)
	}
	if _, err := store.Save("x", ModeProxy, "", "saved", nil, samplePackets()); err == nil {
		t.Fatal("Save with corrupt index succeeded, want clear error")
	}
	if _, _, err := store.Load("abcd"); err == nil {
		t.Fatal("Load with corrupt index succeeded, want clear error")
	}
	leftovers, err := os.ReadDir(store.Dir())
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(leftovers) != 1 || leftovers[0].Name() != "index.json" {
		t.Fatalf("corrupt-index operations left files behind: %v", leftovers)
	}

	if err := os.WriteFile(indexPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := store.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("List with empty index = %+v, %v; want empty success", list, err)
	}
}

func TestLocalHistoryStoreRejectsInvalidIDs(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)
	outside := filepath.Join(filepath.Dir(store.Dir()), "escape.pcap")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}

	ids := []string{
		"",
		"..",
		"../escape",
		"../escape.pcap",
		"a/b",
		`a\b`,
		"UPPER",
		"with space",
		"dot.name",
		strings.Repeat("a", historyIDMaxBytes+1),
		"中文ID",
	}
	for _, id := range ids {
		if _, _, err := store.Load(id); !errors.Is(err, ErrHistoryNotFound) {
			t.Errorf("Load(%q) = %v, want ErrHistoryNotFound", id, err)
		}
		if err := store.Delete(id); !errors.Is(err, ErrHistoryNotFound) {
			t.Errorf("Delete(%q) = %v, want ErrHistoryNotFound", id, err)
		}
		if _, err := store.Rename(id, "valid name"); !errors.Is(err, ErrHistoryNotFound) {
			t.Errorf("Rename(%q) = %v, want ErrHistoryNotFound", id, err)
		}
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "outside" {
		t.Errorf("outside file was touched: %q, %v", data, err)
	}
}

func TestLocalHistoryStoreRejectsSymlinkedPCAP(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)
	entry, err := store.Save("real", ModeProxy, "", "saved", nil, samplePackets())
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target.pcap")
	if err := os.WriteFile(target, []byte("outside-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(entry.PCAPPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, entry.PCAPPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("List exposed symlinked pcap: %+v", list)
	}
	if _, _, err := store.Load(entry.ID); err == nil {
		t.Error("Load followed a symlinked pcap")
	}
	if err := store.Delete(entry.ID); err == nil {
		t.Error("Delete removed an entry whose pcap is a symlink")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "outside-data" {
		t.Errorf("symlink target was modified: %q, %v", data, err)
	}
}

func TestLocalHistoryStoreRenameValidation(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)
	entry, err := store.Save("original", ModeProxy, "", "saved", nil, samplePackets())
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	for _, bad := range []string{
		"",
		"   ",
		strings.Repeat("x", historyNameMaxBytes+1),
		"ctrl\x00char",
		"line\nfeed",
	} {
		if _, err := store.Rename(entry.ID, bad); err == nil {
			t.Errorf("Rename accepted %q", bad)
		}
	}
	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].Name != "original" {
		t.Fatalf("failed renames changed the entry: %+v, %v", list, err)
	}

	renamed, err := store.Rename(entry.ID, "  trimmed  ")
	if err != nil || renamed.Name != "trimmed" {
		t.Fatalf("Rename = %+v, %v; want trimmed", renamed, err)
	}
	cjk120 := strings.Repeat("中", 40) // exactly 120 UTF-8 bytes
	if _, err := store.Rename(entry.ID, cjk120); err != nil {
		t.Errorf("Rename with a 120-byte CJK name: %v", err)
	}
	cjk123 := strings.Repeat("中", 41)
	if _, err := store.Rename(entry.ID, cjk123); err == nil {
		t.Error("Rename accepted a 123-byte CJK name")
	}
	if _, err := store.Rename("missing-entry", "name"); !errors.Is(err, ErrHistoryNotFound) {
		t.Errorf("Rename missing id = %v, want ErrHistoryNotFound", err)
	}
}

func TestLocalHistoryStoreConcurrentAccess(t *testing.T) {
	withTestPCAP(t)
	store := newTestHistoryStore(t)
	stable, err := store.Save("stable", ModeProxy, "", "saved", nil, samplePackets())
	if err != nil {
		t.Fatalf("Save stable: %v", err)
	}
	victim, err := store.Save("victim", ModeProxy, "", "saved", nil, samplePackets())
	if err != nil {
		t.Fatalf("Save victim: %v", err)
	}

	const writers, perWriter = 3, 5
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				if _, err := store.Save(fmt.Sprintf("w%d-%02d", w, i), ModeProxy, "", "saved", nil, samplePackets()); err != nil {
					t.Errorf("concurrent Save: %v", err)
					return
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 25; i++ {
			if _, err := store.List(); err != nil {
				t.Errorf("concurrent List: %v", err)
				return
			}
			if _, _, err := store.Load(stable.ID); err != nil {
				t.Errorf("concurrent Load: %v", err)
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			if _, err := store.Rename(stable.ID, fmt.Sprintf("stable-%d", i)); err != nil {
				t.Errorf("concurrent Rename: %v", err)
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := store.Delete(victim.ID); err != nil {
			t.Errorf("concurrent Delete: %v", err)
		}
	}()
	wg.Wait()

	list, err := store.List()
	if err != nil {
		t.Fatalf("List after concurrency: %v", err)
	}
	wantEntries := 2 + writers*perWriter - 1
	if len(list) != wantEntries {
		t.Fatalf("entries = %d, want %d", len(list), wantEntries)
	}
	seen := make(map[string]struct{}, len(list))
	for _, entry := range list {
		if _, dup := seen[entry.ID]; dup {
			t.Errorf("duplicate entry %q", entry.ID)
		}
		seen[entry.ID] = struct{}{}
		if _, err := os.Stat(entry.PCAPPath); err != nil {
			t.Errorf("missing pcap for %q: %v", entry.ID, err)
		}
	}
	if _, ok := seen[victim.ID]; ok {
		t.Error("deleted victim is still listed")
	}
	got, found := HistoryEntry{}, false
	for _, entry := range list {
		if entry.ID == stable.ID {
			got, found = entry, true
			break
		}
	}
	if !found {
		t.Fatal("stable entry disappeared")
	}
	if !strings.HasPrefix(got.Name, "stable-") {
		t.Errorf("stable name = %q, want a stable-* rename", got.Name)
	}
}
