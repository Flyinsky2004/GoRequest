package ipgeo

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	// downloadSource is the only production source. Tests exercise the
	// unexported download function with a loopback server instead.
	downloadSource = "https://raw.githubusercontent.com/Flyinsky2004/GoRequest/dbip-2026-11/resource/dbip-country-lite-2026-11.mmdb.gz"

	// downloadTimeout bounds the whole fetch, including the response body.
	downloadTimeout = 2 * time.Minute
	// maxRedirects bounds how many redirect hops are followed; the original
	// request is not counted.
	maxRedirects = 3
)

// Download fetches the pinned gzip archive over the user-triggered network
// path, verifies the compressed and decompressed layers, confirms the database
// parses, and installs it into dir. The installed file is replaced atomically
// via a 0600 temporary file in the same directory; any failure leaves an
// existing database untouched.
func Download(ctx context.Context, dir string) (*Database, error) {
	return download(ctx, dir, downloadSource)
}

// download is the testable core: source is injectable for a loopback test
// server and is never exposed through the exported API.
func download(ctx context.Context, dir string, source string) (*Database, error) {
	if dir == "" {
		return nil, fmt.Errorf("%w: empty database directory", ErrInstall)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDownload, err)
	}
	archive, err := fetchArchive(ctx, source)
	if err != nil {
		return nil, err
	}
	raw, err := decompressArchive(archive)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDownload, err)
	}
	db, err := newDatabase(raw)
	if err != nil {
		return nil, err
	}
	// Bytes are fully verified, but honor a cancellation raised during the
	// validation work instead of installing after the caller gave up.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDownload, err)
	}
	if err := installDatabase(dir, raw); err != nil {
		return nil, err
	}
	return db, nil
}

// fetchArchive performs one GET with a bounded timeout, an explicit identity
// encoding, and a redirect cap. The body is limited to the pinned archive size
// plus one byte so an oversized response is rejected without unbounded memory;
// Content-Length is ignored entirely.
func fetchArchive(ctx context.Context, source string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownload, err)
	}
	// The payload is already gzip; ask for its exact stored bytes and never
	// let the transport negotiate or unwrap compression.
	req.Header.Set("Accept-Encoding", "identity")

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	client := &http.Client{
		Transport: transport,
		Timeout:   downloadTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, downloadFailure(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: unexpected HTTP status %s", ErrDownload, resp.Status)
	}

	archive, err := io.ReadAll(io.LimitReader(resp.Body, archiveSize+1))
	if err != nil {
		return nil, downloadFailure(ctx, err)
	}
	if len(archive) > archiveSize {
		return nil, fmt.Errorf("%w: gzip archive is larger than %d bytes", ErrTooLarge, archiveSize)
	}
	if len(archive) != archiveSize {
		return nil, fmt.Errorf("%w: gzip archive is %d bytes, want %d", ErrCorrupt, len(archive), archiveSize)
	}
	if !checksumMatches(archive, archiveSHA256) {
		return nil, fmt.Errorf("%w: gzip archive checksum mismatch", ErrCorrupt)
	}
	return archive, nil
}

// downloadFailure keeps context cancellation inspectable while classifying the
// failure as a download error for the UI.
func downloadFailure(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%w: %w", ErrDownload, ctxErr)
	}
	return fmt.Errorf("%w: %v", ErrDownload, err)
}

// decompressArchive expands the pinned archive under an independent size cap
// (database size plus one byte) and verifies the decompressed length and
// checksum. A truncated or malformed stream is ErrCorrupt.
func decompressArchive(archive []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("%w: gzip header: %v", ErrCorrupt, err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(zr, databaseSize+1))
	closeErr := zr.Close()
	if readErr != nil {
		return nil, fmt.Errorf("%w: gzip stream: %v", ErrCorrupt, readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("%w: gzip stream: %v", ErrCorrupt, closeErr)
	}
	if len(raw) > databaseSize {
		return nil, fmt.Errorf("%w: database is larger than %d bytes", ErrTooLarge, databaseSize)
	}
	if len(raw) != databaseSize {
		return nil, fmt.Errorf("%w: database is %d bytes, want %d", ErrCorrupt, len(raw), databaseSize)
	}
	if !checksumMatches(raw, databaseSHA256) {
		return nil, fmt.Errorf("%w: database checksum mismatch", ErrCorrupt)
	}
	return raw, nil
}

// installDatabase writes verified bytes to one unique 0600 temporary file in
// dir, flushes it, closes it, and renames it over the fixed target. Cleanup is
// limited to the temporary file this call created.
func installDatabase(dir string, raw []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: create directory: %v", ErrInstall, err)
	}
	tmp, err := os.CreateTemp(dir, ".dbip-*.tmp")
	if err != nil {
		return fmt.Errorf("%w: create temporary file: %v", ErrInstall, err)
	}
	tmpName := tmp.Name()
	installed := false
	defer func() {
		if installed {
			return
		}
		tmp.Close()
		os.Remove(tmpName)
	}()

	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("%w: set temporary file mode: %v", ErrInstall, err)
	}
	if n, err := tmp.Write(raw); err != nil {
		return fmt.Errorf("%w: write database: %v", ErrInstall, err)
	} else if n != len(raw) {
		return fmt.Errorf("%w: short write of %d/%d bytes", ErrInstall, n, len(raw))
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("%w: sync database: %v", ErrInstall, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%w: close database: %v", ErrInstall, err)
	}
	if err := os.Rename(tmpName, filepath.Join(dir, dbFileName)); err != nil {
		return fmt.Errorf("%w: replace database: %v", ErrInstall, err)
	}
	installed = true
	return nil
}
