package ipgeo

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func gzipPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("write gzip: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func payloadHandler(payload []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	})
}

func serveHandler(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func installedFile(dir string) string { return filepath.Join(dir, dbFileName) }

func TestDownloadSourcePinned(t *testing.T) {
	const want = "https://raw.githubusercontent.com/Flyinsky2004/GoRequest/dbip-2026-11/resource/dbip-country-lite-2026-11.mmdb.gz"
	if downloadSource != want {
		t.Fatalf("downloadSource = %q, want %q", downloadSource, want)
	}
	if !strings.HasSuffix(downloadSource, "/"+gzFileName) {
		t.Fatalf("downloadSource %q does not end in the pinned archive name", downloadSource)
	}
}

func TestDownloadEmptyDirectory(t *testing.T) {
	db, err := Download(context.Background(), "")
	if db != nil || !errors.Is(err, ErrInstall) {
		t.Fatalf("Download(empty dir) = %v, %v; want nil database and ErrInstall", db, err)
	}
}

func TestDownloadInstallsAndReloads(t *testing.T) {
	archive := stockArchiveBytes(t)
	dir := t.TempDir()
	// An older database must be replaced on success.
	if err := os.WriteFile(installedFile(dir), []byte("old database bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := serveHandler(t, payloadHandler(archive))

	db, err := download(context.Background(), dir, ts.URL)
	if err != nil {
		t.Fatalf("download = %v, want success", err)
	}
	if db == nil {
		t.Fatal("download returned a nil database")
	}
	if _, ok := db.Lookup(firstPublicTarget(t, db), "en"); !ok {
		t.Fatal("downloaded database cannot resolve a bundled probe")
	}

	got, err := os.ReadFile(installedFile(dir))
	if err != nil {
		t.Fatalf("read installed database: %v", err)
	}
	if want := stockDatabaseBytes(t); !bytes.Equal(got, want) {
		t.Fatal("installed database bytes differ from the pinned fixture")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(installedFile(dir))
		if err != nil {
			t.Fatalf("stat installed database: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("installed file mode = %o, want 600", perm)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("list database directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != dbFileName {
		t.Fatalf("database directory = %v, want only %s", entries, dbFileName)
	}

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load(installed dir) = %v", err)
	}
	if _, ok := loaded.Lookup(firstPublicTarget(t, loaded), "zh-CN"); !ok {
		t.Fatal("reloaded installed database cannot resolve a bundled probe")
	}

	// Repeated downloads replace the same file instead of accumulating files.
	if _, err := download(context.Background(), dir, ts.URL); err != nil {
		t.Fatalf("second download = %v, want success", err)
	}
}

func TestDownloadPreservesExistingOnFailure(t *testing.T) {
	archive := stockArchiveBytes(t)
	corruptArchive := append([]byte(nil), archive...)
	corruptArchive[len(corruptArchive)/2] ^= 0xFF
	zeros := make([]byte, archiveSize)

	cases := []struct {
		name    string
		handler http.Handler
		wantErr error
	}{
		{"server error", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "no", http.StatusInternalServerError)
		}), ErrDownload},
		{"short archive", payloadHandler(archive[:len(archive)-1]), ErrCorrupt},
		{"oversized archive", payloadHandler(append(append([]byte(nil), archive...), 0)), ErrTooLarge},
		{"checksum mismatch", payloadHandler(corruptArchive), ErrCorrupt},
		{"not a gzip archive", payloadHandler(zeros), ErrCorrupt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			old := []byte("previous database bytes")
			if err := os.WriteFile(installedFile(dir), old, 0o600); err != nil {
				t.Fatal(err)
			}
			ts := serveHandler(t, tc.handler)
			db, err := download(context.Background(), dir, ts.URL)
			if db != nil || !errors.Is(err, tc.wantErr) {
				t.Fatalf("download = %v, %v; want nil database and %v", db, err, tc.wantErr)
			}
			got, readErr := os.ReadFile(installedFile(dir))
			if readErr != nil {
				t.Fatalf("read preserved database: %v", readErr)
			}
			if !bytes.Equal(got, old) {
				t.Fatal("failed download modified the existing database")
			}
			entries, listErr := os.ReadDir(dir)
			if listErr != nil {
				t.Fatalf("list database directory: %v", listErr)
			}
			if len(entries) != 1 || entries[0].Name() != dbFileName {
				t.Fatalf("failed download left extra files: %v", entries)
			}
		})
	}
}

func TestDownloadTooLargeWritesNoFiles(t *testing.T) {
	archive := stockArchiveBytes(t)
	payload := append(append([]byte(nil), archive...), 0)
	ts := serveHandler(t, payloadHandler(payload))
	dir := t.TempDir()
	if _, err := download(context.Background(), dir, ts.URL); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("download = %v, want ErrTooLarge", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("list database directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("oversized download wrote files: %v", entries)
	}
}

func TestDownloadCanceledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ts := serveHandler(t, payloadHandler(stockArchiveBytes(t)))
	db, err := download(ctx, t.TempDir(), ts.URL)
	if db != nil || !errors.Is(err, ErrDownload) || !errors.Is(err, context.Canceled) {
		t.Fatalf("download = %v, %v; want ErrDownload wrapping context.Canceled", db, err)
	}
}

func TestDownloadCanceledWhileReading(t *testing.T) {
	started := make(chan struct{})
	ts := serveHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(started)
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()
	db, err := download(ctx, t.TempDir(), ts.URL)
	if db != nil || !errors.Is(err, ErrDownload) || !errors.Is(err, context.Canceled) {
		t.Fatalf("download = %v, %v; want ErrDownload wrapping context.Canceled", db, err)
	}
}

func TestDownloadRedirectLimit(t *testing.T) {
	var hits atomic.Int32
	ts := serveHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	db, err := download(context.Background(), t.TempDir(), ts.URL)
	if db != nil || !errors.Is(err, ErrDownload) {
		t.Fatalf("download = %v, %v; want nil database and ErrDownload", db, err)
	}
	if got := hits.Load(); got != maxRedirects+1 {
		t.Fatalf("redirect requests = %d, want %d", got, maxRedirects+1)
	}
}

func TestDownloadSendsIdentityEncoding(t *testing.T) {
	archive := stockArchiveBytes(t)
	headers := make(chan string, 1)
	ts := serveHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Get("Accept-Encoding")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(archive)
	}))
	if _, err := download(context.Background(), t.TempDir(), ts.URL); err != nil {
		t.Fatalf("download = %v, want success", err)
	}
	if got := <-headers; got != "identity" {
		t.Fatalf("Accept-Encoding = %q, want identity", got)
	}
}

func TestDecompressArchive(t *testing.T) {
	archive := stockArchiveBytes(t)
	want := stockDatabaseBytes(t)

	got, err := decompressArchive(archive)
	if err != nil {
		t.Fatalf("decompressArchive(stock) = %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("decompressed bytes differ from the pinned database")
	}

	if _, err := decompressArchive(archive[:len(archive)-1]); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated gzip error = %v, want ErrCorrupt", err)
	}
	if _, err := decompressArchive(make([]byte, archiveSize)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("invalid gzip header error = %v, want ErrCorrupt", err)
	}
	if _, err := decompressArchive(gzipPayload(t, []byte("short"))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("short database error = %v, want ErrCorrupt", err)
	}
	if _, err := decompressArchive(gzipPayload(t, make([]byte, databaseSize+1))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized database error = %v, want ErrTooLarge", err)
	}
	corrupt := append([]byte(nil), want...)
	corrupt[len(corrupt)/2] ^= 0xFF
	if _, err := decompressArchive(gzipPayload(t, corrupt)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt database error = %v, want ErrCorrupt", err)
	}
}

func TestNewDatabaseRejectsUnparseable(t *testing.T) {
	if _, err := newDatabase(make([]byte, databaseSize)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("newDatabase(zeros) error = %v, want ErrCorrupt", err)
	}
}

func TestInstallDatabaseFailure(t *testing.T) {
	base := t.TempDir()
	blocked := filepath.Join(base, "not-a-directory")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installDatabase(blocked, []byte("data")); !errors.Is(err, ErrInstall) {
		t.Fatalf("installDatabase(blocked path) error = %v, want ErrInstall", err)
	}
}
