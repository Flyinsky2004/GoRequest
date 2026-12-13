package capture

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	historyIndexName    = "index.json"
	historyPCAPSuffix   = ".pcap"
	historyTempPrefix   = ".gorequest-history-"
	historyNameMaxBytes = 120
	historyIDMaxBytes   = 128
	historyIDAttempts   = 16
)

var (
	errHistoryNoPackets    = errors.New("capture history: no packets to save")
	errHistoryFileTooLarge = errors.New("capture history: file exceeds MaxHistoryFileBytes")
	errHistoryUnsafeFile   = errors.New("capture history: refusing symlink or non-regular file")
)

func init() {
	registerHistoryStore(openLocalHistoryStore)
}

// localHistoryStore persists capture archives in a directory owned by the
// application, never inside a Git project workspace. All exported methods
// serialize on mu so the index and PCAP files stay consistent.
type localHistoryStore struct {
	mu  sync.Mutex
	dir string
}

var _ HistoryStore = (*localHistoryStore)(nil)

func openLocalHistoryStore(dir string) (HistoryStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: empty history directory", ErrHistoryUnavailable)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve history directory: %v", ErrHistoryUnavailable, err)
	}
	abs = filepath.Clean(abs)
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("%w: create history directory: %v", ErrHistoryUnavailable, err)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, fmt.Errorf("%w: inspect history directory: %v", ErrHistoryUnavailable, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// A caller-provided root may be a symlink; resolve it so containment
		// checks compare against the real location.
		real, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve history directory symlink: %v", ErrHistoryUnavailable, err)
		}
		abs = filepath.Clean(real)
		info, err = os.Lstat(abs)
		if err != nil {
			return nil, fmt.Errorf("%w: inspect history directory: %v", ErrHistoryUnavailable, err)
		}
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: history path is not a directory", ErrHistoryUnavailable)
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(abs, 0o700); err != nil {
			return nil, fmt.Errorf("%w: secure history directory permissions: %v", ErrHistoryUnavailable, err)
		}
	}
	return &localHistoryStore{dir: abs}, nil
}

// Dir returns the absolute history directory.
func (s *localHistoryStore) Dir() string { return s.dir }

// List returns stored entries newest first. Index entries whose PCAP file is
// missing, symlinked, or not a regular file are skipped.
func (s *localHistoryStore) List() ([]HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadIndexLocked()
	if err != nil {
		return nil, err
	}
	out := make([]HistoryEntry, 0, len(entries))
	for _, entry := range entries {
		path, err := historyPCAPPath(s.dir, entry.ID)
		if err != nil {
			continue
		}
		info, err := historyRegularFile(path)
		if err != nil {
			continue
		}
		entry.PCAPPath = path
		entry.FileSize = info.Size()
		out = append(out, entry)
	}
	sortHistoryEntries(out)
	return out, nil
}

// Save writes packets as a new PCAP file and records its metadata in the
// index. The PCAP is written before the index so a failed index update never
// points at missing data.
func (s *localHistoryStore) Save(name string, mode Mode, scope, source string, records []Record, packets []PacketRecord) (HistoryEntry, error) {
	if len(packets) == 0 {
		return HistoryEntry{}, errHistoryNoPackets
	}
	display, err := historyDisplayName(name)
	if err != nil {
		return HistoryEntry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadIndexLocked()
	if err != nil {
		return HistoryEntry{}, err
	}
	entries = s.pruneMissingLocked(entries)
	now := s.nextCreatedAtLocked(entries)
	if display == "" {
		display = defaultHistoryName(now)
	}
	id, err := s.newHistoryIDLocked(now, entries)
	if err != nil {
		return HistoryEntry{}, err
	}
	path, err := historyPCAPPath(s.dir, id)
	if err != nil {
		return HistoryEntry{}, err
	}
	written, size, err := s.writePCAPLocked(path, packets)
	if err != nil {
		return HistoryEntry{}, err
	}
	entry := HistoryEntry{
		ID:          id,
		Name:        display,
		CreatedAt:   now,
		Mode:        mode,
		Scope:       scope,
		FlowCount:   len(records),
		PacketCount: written,
		FileSize:    size,
		PCAPPath:    path,
		Source:      source,
	}
	entries = append(entries, entry)
	entries, err = s.enforceLimitLocked(entries)
	if err != nil {
		_ = os.Remove(path)
		return HistoryEntry{}, err
	}
	if err := s.writeIndexLocked(entries); err != nil {
		_ = os.Remove(path)
		return HistoryEntry{}, err
	}
	return entry, nil
}

// ImportFile validates an external PCAP with OpenPCAPFile, copies it into the
// store, and records its real flow and packet counts.
func (s *localHistoryStore) ImportFile(name, srcPath, source string) (HistoryEntry, error) {
	if strings.TrimSpace(srcPath) == "" {
		return HistoryEntry{}, errors.New("capture history: empty source path")
	}
	display, err := historyDisplayName(name)
	if err != nil {
		return HistoryEntry{}, err
	}
	srcInfo, err := os.Lstat(srcPath)
	if err != nil {
		return HistoryEntry{}, fmt.Errorf("capture history: inspect source file: %w", err)
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.Mode().IsRegular() {
		return HistoryEntry{}, fmt.Errorf("%w: source %q", errHistoryUnsafeFile, srcPath)
	}
	if srcInfo.Size() > MaxHistoryFileBytes {
		return HistoryEntry{}, fmt.Errorf("%w: source is %d bytes, limit is %d", errHistoryFileTooLarge, srcInfo.Size(), MaxHistoryFileBytes)
	}
	arc, err := OpenPCAPFile(srcPath)
	if err != nil {
		return HistoryEntry{}, fmt.Errorf("capture history: open source pcap: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadIndexLocked()
	if err != nil {
		return HistoryEntry{}, err
	}
	entries = s.pruneMissingLocked(entries)
	now := s.nextCreatedAtLocked(entries)
	if display == "" {
		display = defaultHistoryName(now)
	}
	id, err := s.newHistoryIDLocked(now, entries)
	if err != nil {
		return HistoryEntry{}, err
	}
	path, err := historyPCAPPath(s.dir, id)
	if err != nil {
		return HistoryEntry{}, err
	}
	size, err := s.copyPCAPLocked(srcPath, path)
	if err != nil {
		return HistoryEntry{}, err
	}
	entry := HistoryEntry{
		ID:          id,
		Name:        display,
		CreatedAt:   now,
		FlowCount:   historyArchiveFlowCount(arc),
		PacketCount: len(arc.Packets),
		FileSize:    size,
		PCAPPath:    path,
		Source:      source,
	}
	entries = append(entries, entry)
	entries, err = s.enforceLimitLocked(entries)
	if err != nil {
		_ = os.Remove(path)
		return HistoryEntry{}, err
	}
	if err := s.writeIndexLocked(entries); err != nil {
		_ = os.Remove(path)
		return HistoryEntry{}, err
	}
	return entry, nil
}

// Load decodes the stored PCAP for id and returns its archive with the current
// display name plus the matching index entry.
func (s *localHistoryStore) Load(id string) (*CaptureArchive, HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validHistoryID(id) {
		return nil, HistoryEntry{}, invalidHistoryIDError(id)
	}
	entries, err := s.loadIndexLocked()
	if err != nil {
		return nil, HistoryEntry{}, err
	}
	var entry HistoryEntry
	found := false
	for _, candidate := range entries {
		if candidate.ID == id {
			entry = candidate
			found = true
			break
		}
	}
	if !found {
		return nil, HistoryEntry{}, ErrHistoryNotFound
	}
	path, err := historyPCAPPath(s.dir, id)
	if err != nil {
		return nil, HistoryEntry{}, err
	}
	info, err := historyRegularFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, HistoryEntry{}, ErrHistoryNotFound
	}
	if err != nil {
		return nil, HistoryEntry{}, err
	}
	arc, err := OpenPCAPFile(path)
	if err != nil {
		return nil, HistoryEntry{}, fmt.Errorf("capture history: open %q: %w", id, err)
	}
	if arc == nil {
		arc = &CaptureArchive{}
	}
	arc.Name = entry.Name
	entry.PCAPPath = path
	entry.FileSize = info.Size()
	return arc, entry, nil
}

// Rename updates the display name of an existing entry.
func (s *localHistoryStore) Rename(id, newName string) (HistoryEntry, error) {
	display, err := historyDisplayName(newName)
	if err != nil {
		return HistoryEntry{}, err
	}
	if display == "" {
		return HistoryEntry{}, errors.New("capture history: name is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validHistoryID(id) {
		return HistoryEntry{}, invalidHistoryIDError(id)
	}
	entries, err := s.loadIndexLocked()
	if err != nil {
		return HistoryEntry{}, err
	}
	index := slices.IndexFunc(entries, func(e HistoryEntry) bool { return e.ID == id })
	if index < 0 {
		return HistoryEntry{}, ErrHistoryNotFound
	}
	updated := entries[index]
	updated.Name = display
	entries[index] = updated
	sortHistoryEntries(entries)
	if err := s.writeIndexLocked(entries); err != nil {
		return HistoryEntry{}, err
	}
	return updated, nil
}

// Delete removes an entry from the index first and then removes its PCAP file.
// Symlinks and non-regular files are refused and never followed.
func (s *localHistoryStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validHistoryID(id) {
		return invalidHistoryIDError(id)
	}
	entries, err := s.loadIndexLocked()
	if err != nil {
		return err
	}
	index := slices.IndexFunc(entries, func(e HistoryEntry) bool { return e.ID == id })
	if index < 0 {
		return ErrHistoryNotFound
	}
	path, err := historyPCAPPath(s.dir, id)
	if err != nil {
		return err
	}
	info, statErr := os.Lstat(path)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("capture history: inspect pcap: %w", statErr)
	}
	if statErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return fmt.Errorf("%w: pcap %q", errHistoryUnsafeFile, id)
	}
	entries = slices.Delete(entries, index, index+1)
	if err := s.writeIndexLocked(entries); err != nil {
		return err
	}
	if statErr == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("capture history: remove pcap: %w", err)
		}
	}
	return nil
}

// loadIndexLocked reads index.json. A missing or empty index is treated as an
// empty list; malformed JSON returns a clear error instead of panicking.
func (s *localHistoryStore) loadIndexLocked() ([]HistoryEntry, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, historyIndexName))
	if errors.Is(err, os.ErrNotExist) {
		return []HistoryEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("capture history: read index: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return []HistoryEntry{}, nil
	}
	entries := []HistoryEntry{}
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("%w: index.json is corrupt: %v", ErrHistoryUnavailable, err)
	}
	if entries == nil {
		entries = []HistoryEntry{}
	}
	return entries, nil
}

// writeIndexLocked atomically replaces index.json through a temporary file in
// the same directory.
func (s *localHistoryStore) writeIndexLocked(entries []HistoryEntry) error {
	if entries == nil {
		entries = []HistoryEntry{}
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return fmt.Errorf("capture history: encode index: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(s.dir, historyTempPrefix+"index-*.tmp")
	if err != nil {
		return fmt.Errorf("capture history: create index temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("capture history: secure index temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("capture history: write index: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("capture history: sync index: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("capture history: close index: %w", err)
	}
	if err := renameReplaceHistoryFile(tmpPath, filepath.Join(s.dir, historyIndexName)); err != nil {
		return fmt.Errorf("capture history: install index: %w", err)
	}
	cleanup = false
	return nil
}

// writePCAPLocked streams WritePCAP output into a bounded temporary file and
// atomically installs it at dst.
func (s *localHistoryStore) writePCAPLocked(dst string, packets []PacketRecord) (int, int64, error) {
	tmp, err := os.CreateTemp(s.dir, historyTempPrefix+"pcap-*.tmp")
	if err != nil {
		return 0, 0, fmt.Errorf("capture history: create pcap temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return 0, 0, fmt.Errorf("capture history: secure pcap temp file: %w", err)
	}
	limited := &historyLimitWriter{w: tmp, limit: MaxHistoryFileBytes}
	written, err := WritePCAP(limited, packets)
	if err != nil {
		if errors.Is(err, errHistoryFileTooLarge) {
			return 0, 0, fmt.Errorf("%w: limit is %d bytes", errHistoryFileTooLarge, MaxHistoryFileBytes)
		}
		return 0, 0, fmt.Errorf("capture history: write pcap: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return 0, 0, fmt.Errorf("capture history: sync pcap: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, 0, fmt.Errorf("capture history: close pcap: %w", err)
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		return 0, 0, fmt.Errorf("capture history: stat pcap: %w", err)
	}
	if info.Size() > MaxHistoryFileBytes {
		return 0, 0, fmt.Errorf("%w: limit is %d bytes", errHistoryFileTooLarge, MaxHistoryFileBytes)
	}
	if err := renameReplaceHistoryFile(tmpPath, dst); err != nil {
		return 0, 0, fmt.Errorf("capture history: install pcap: %w", err)
	}
	cleanup = false
	return written, info.Size(), nil
}

// copyPCAPLocked copies src into a bounded temporary file and atomically
// installs it at dst.
func (s *localHistoryStore) copyPCAPLocked(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, fmt.Errorf("capture history: open source: %w", err)
	}
	defer in.Close()
	srcInfo, err := in.Stat()
	if err != nil {
		return 0, fmt.Errorf("capture history: stat source: %w", err)
	}
	if !srcInfo.Mode().IsRegular() {
		return 0, fmt.Errorf("%w: source %q", errHistoryUnsafeFile, src)
	}
	tmp, err := os.CreateTemp(s.dir, historyTempPrefix+"import-*.tmp")
	if err != nil {
		return 0, fmt.Errorf("capture history: create import temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return 0, fmt.Errorf("capture history: secure import temp file: %w", err)
	}
	written, err := io.Copy(tmp, io.LimitReader(in, MaxHistoryFileBytes+1))
	if err != nil {
		return 0, fmt.Errorf("capture history: copy source: %w", err)
	}
	if written > MaxHistoryFileBytes {
		return 0, fmt.Errorf("%w: limit is %d bytes", errHistoryFileTooLarge, MaxHistoryFileBytes)
	}
	if err := tmp.Sync(); err != nil {
		return 0, fmt.Errorf("capture history: sync import: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, fmt.Errorf("capture history: close import: %w", err)
	}
	if err := renameReplaceHistoryFile(tmpPath, dst); err != nil {
		return 0, fmt.Errorf("capture history: install import: %w", err)
	}
	cleanup = false
	return written, nil
}

// pruneMissingLocked drops index entries that cannot be served: invalid IDs,
// duplicate IDs, missing files, and symlinks or non-regular files.
func (s *localHistoryStore) pruneMissingLocked(entries []HistoryEntry) []HistoryEntry {
	seen := make(map[string]struct{}, len(entries))
	out := make([]HistoryEntry, 0, len(entries))
	for _, entry := range entries {
		if _, ok := seen[entry.ID]; ok {
			continue
		}
		path, err := historyPCAPPath(s.dir, entry.ID)
		if err != nil {
			continue
		}
		info, err := historyRegularFile(path)
		if err != nil {
			continue
		}
		seen[entry.ID] = struct{}{}
		entry.PCAPPath = path
		entry.FileSize = info.Size()
		out = append(out, entry)
	}
	return out
}

// enforceLimitLocked keeps at most MaxHistoryEntries newest entries and
// removes the PCAP files of evicted entries. It returns entries sorted newest
// first.
func (s *localHistoryStore) enforceLimitLocked(entries []HistoryEntry) ([]HistoryEntry, error) {
	sortHistoryEntries(entries)
	if len(entries) <= MaxHistoryEntries {
		return entries, nil
	}
	kept := entries[:MaxHistoryEntries]
	for _, old := range entries[MaxHistoryEntries:] {
		path, err := historyPCAPPath(s.dir, old.ID)
		if err != nil {
			continue
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("capture history: inspect expired pcap: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("capture history: remove expired pcap: %w", err)
		}
	}
	return kept, nil
}

// nextCreatedAtLocked returns a strictly increasing timestamp so entries sort
// deterministically even when several saves happen within one clock tick.
func (s *localHistoryStore) nextCreatedAtLocked(entries []HistoryEntry) time.Time {
	now := time.Now().UTC()
	for _, entry := range entries {
		if !now.After(entry.CreatedAt) {
			now = entry.CreatedAt.Add(time.Nanosecond)
		}
	}
	return now
}

// newHistoryIDLocked returns a unique YYYYMMDD-HHMMSS-<8 hex> identifier.
func (s *localHistoryStore) newHistoryIDLocked(now time.Time, entries []HistoryEntry) (string, error) {
	existing := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		existing[entry.ID] = struct{}{}
	}
	prefix := now.Format("20060102-150405")
	for attempt := 0; attempt < historyIDAttempts; attempt++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", fmt.Errorf("capture history: generate id: %w", err)
		}
		id := prefix + "-" + hex.EncodeToString(b[:])
		if _, ok := existing[id]; ok {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.dir, id+historyPCAPSuffix)); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("capture history: check id: %w", err)
		}
		return id, nil
	}
	return "", errors.New("capture history: could not allocate a unique id")
}

func defaultHistoryName(now time.Time) string {
	return "capture-" + now.Format("20060102-150405")
}

// historyDisplayName trims surrounding whitespace and validates length and
// control characters. An empty return without error means "use the default".
func historyDisplayName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > historyNameMaxBytes {
		return "", fmt.Errorf("capture history: name is %d bytes, limit is %d", len(trimmed), historyNameMaxBytes)
	}
	if !utf8.ValidString(trimmed) {
		return "", errors.New("capture history: name is not valid UTF-8")
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", errors.New("capture history: name contains control characters")
		}
	}
	return trimmed, nil
}

func validHistoryID(id string) bool {
	if id == "" || len(id) > historyIDMaxBytes {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func invalidHistoryIDError(id string) error {
	return fmt.Errorf("%w: invalid id %q", ErrHistoryNotFound, id)
}

// historyPCAPPath validates id and returns dir/<id>.pcap after proving the
// result stays strictly inside dir.
func historyPCAPPath(dir, id string) (string, error) {
	if !validHistoryID(id) {
		return "", invalidHistoryIDError(id)
	}
	path := filepath.Join(dir, id+historyPCAPSuffix)
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("capture history: pcap path escapes history directory")
	}
	return path, nil
}

// historyRegularFile lstat's path and requires a regular, non-symlink file.
func historyRegularFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", errHistoryUnsafeFile, path)
	}
	return info, nil
}

func sortHistoryEntries(entries []HistoryEntry) {
	slices.SortFunc(entries, func(a, b HistoryEntry) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
}

func historyArchiveFlowCount(arc *CaptureArchive) int {
	if arc == nil {
		return 0
	}
	if len(arc.Records) > 0 {
		return len(arc.Records)
	}
	seen := make(map[uint64]struct{}, len(arc.Packets))
	for _, pkt := range arc.Packets {
		seen[pkt.FlowID] = struct{}{}
	}
	return len(seen)
}

// renameReplaceHistoryFile installs tmp at dst. Windows cannot rename over an
// existing file, so on that platform the destination is removed and the rename
// retried; POSIX keeps the atomic rename path.
func renameReplaceHistoryFile(tmp, dst string) error {
	err := os.Rename(tmp, dst)
	if err == nil {
		return nil
	}
	if runtime.GOOS != "windows" {
		return err
	}
	if removeErr := os.Remove(dst); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return err
	}
	return os.Rename(tmp, dst)
}

// historyLimitWriter fails a write that would grow the stream beyond limit.
type historyLimitWriter struct {
	w     io.Writer
	limit int64
	n     int64
}

func (l *historyLimitWriter) Write(p []byte) (int, error) {
	if l.n+int64(len(p)) > l.limit {
		return 0, errHistoryFileTooLarge
	}
	n, err := l.w.Write(p)
	l.n += int64(n)
	return n, err
}
