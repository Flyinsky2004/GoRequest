// Package ipgeo answers country/continent lookups from the pinned DB-IP
// "IP to Country Lite" database entirely offline.
//
// The database is identified by a fixed version, byte length, and SHA-256
// digest. Load parses the installed file into an ordinary read-only Go byte
// slice (maxminddb.FromBytes), so the file on disk is never memory-mapped and
// can be replaced while lookups are in flight, including on Windows.
package ipgeo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/oschwald/maxminddb-golang"
)

// Version is the DB-IP monthly release this package accepts.
const Version = "2026-11"

const (
	// dbFileName is the installed database name inside the caller-provided
	// private directory. The compressed copy shares the same base name.
	dbFileName = "dbip-country-lite-2026-11.mmdb"
	gzFileName = dbFileName + ".gz"

	// databaseSize and archiveSize are the exact byte lengths of the pinned
	// uncompressed and gzip files. Both are verified; Content-Length from an
	// HTTP response is never trusted.
	databaseSize = 8515063
	archiveSize  = 4205904

	// databaseSHA256 and archiveSHA256 pin the exact bytes of the 2026-11
	// release (resource/*.mmdb and resource/*.mmdb.gz at the repository root).
	databaseSHA256 = "145ce5dfb812d8de28547e6289bb5c5f8b3df2f1dea21d324d5b575e0431311f"
	archiveSHA256  = "75fe430010f6d38a8c4331c202bf0df6ce3221a6e6d823b9e5a6d951e4cf9758"

	// databaseType is the MaxMind DB metadata database_type of this release.
	databaseType = "DBIP-Country-Lite"
)

// Sentinel errors let the UI classify failures without showing low-level
// details. Load reports a missing or empty database directory with
// os.ErrNotExist; every other validation problem is ErrCorrupt.
var (
	// ErrCorrupt means bytes claiming to be the pinned database failed the
	// size, checksum, metadata, or country/continent schema checks.
	ErrCorrupt = errors.New("ipgeo: invalid IP database")
	// ErrDownload means the archive could not be fetched: network, HTTP,
	// redirect, or read failure, including context cancellation.
	ErrDownload = errors.New("ipgeo: IP database download failed")
	// ErrTooLarge means an HTTP body or decompressed stream exceeded the
	// pinned database size.
	ErrTooLarge = errors.New("ipgeo: IP database data is too large")
	// ErrInstall means the verified bytes could not be written into the
	// caller-provided private directory.
	ErrInstall = errors.New("ipgeo: IP database install failed")
)

// Database is an immutable, read-only view of one loaded database. It is safe
// for concurrent lookups; callers never close it because it owns no file or
// system resource beyond ordinary Go memory.
type Database struct {
	reader *maxminddb.Reader
}

// Location is the country/continent result of one lookup. Names are already
// resolved for the requested language; no maps escape this package.
type Location struct {
	CountryCode   string
	Country       string
	ContinentCode string
	Continent     string
}

// lookupRecord mirrors only the fields this package consumes. The maps are
// decoded per lookup into the caller's local struct and never retained.
type lookupRecord struct {
	Country struct {
		ISOCode string            `maxminddb:"iso_code"`
		Names   map[string]string `maxminddb:"names"`
	} `maxminddb:"country"`
	Continent struct {
		Code  string            `maxminddb:"code"`
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"continent"`
}

// schemaProbes are public addresses guaranteed to be present in the pinned
// release. Loading requires at least one fully decoded country+continent
// record so a wrong schema fails closed instead of returning empty locations.
var schemaProbes = [...]netip.Addr{
	netip.MustParseAddr("1.1.1.1"),
	netip.MustParseAddr("8.8.8.8"),
}

// specialPrefixes are reserved or special-purpose ranges that can still be
// reported as global unicast by netip and are never geolocated. Private,
// loopback, link-local, multicast, and unspecified addresses are rejected by
// address flags in publicAddress.
var specialPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this" network (RFC 1122)
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1 (RFC 5737)
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking (RFC 2544)
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2 (RFC 5737)
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3 (RFC 5737)
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved + limited broadcast
	netip.MustParsePrefix("100::/64"),        // discard-only IPv6 (RFC 6666)
	netip.MustParsePrefix("2001:db8::/32"),   // documentation (RFC 3849)
}

// Load reads the fixed-version database from dir, rejects a missing empty
// argument, symbolic links, wrong lengths, and checksum mismatches, then
// builds an in-memory reader and confirms its metadata and schema. A missing
// database satisfies errors.Is(err, os.ErrNotExist).
func Load(dir string) (*Database, error) {
	if dir == "" {
		return nil, fmt.Errorf("ipgeo: database is not installed: %w", os.ErrNotExist)
	}
	path := filepath.Join(dir, dbFileName)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, loadError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: database file is a symbolic link", ErrCorrupt)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: database path is not a regular file", ErrCorrupt)
	}
	if info.Size() != databaseSize {
		return nil, fmt.Errorf("%w: database is %d bytes, want %d", ErrCorrupt, info.Size(), databaseSize)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, loadError(err)
	}
	if len(data) != databaseSize {
		return nil, fmt.Errorf("%w: database is %d bytes, want %d", ErrCorrupt, len(data), databaseSize)
	}
	if !checksumMatches(data, databaseSHA256) {
		return nil, fmt.Errorf("%w: database checksum mismatch", ErrCorrupt)
	}
	return newDatabase(data)
}

// loadError maps a failed stat/read to the public error surface. Only a
// genuinely missing file is reported as os.ErrNotExist; any other I/O problem
// is treated as an unusable database.
func loadError(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("ipgeo: database is not installed: %w", os.ErrNotExist)
	}
	return fmt.Errorf("%w: read database: %v", ErrCorrupt, err)
}

// newDatabase validates the pinned metadata and the country/continent schema
// before any caller can use the reader.
func newDatabase(data []byte) (*Database, error) {
	if len(data) != databaseSize {
		return nil, fmt.Errorf("%w: database is %d bytes, want %d", ErrCorrupt, len(data), databaseSize)
	}
	reader, err := maxminddb.FromBytes(data)
	if err != nil {
		return nil, fmt.Errorf("%w: parse MMDB: %v", ErrCorrupt, err)
	}
	md := reader.Metadata
	if md.DatabaseType != databaseType || (md.IPVersion != 4 && md.IPVersion != 6) || md.NodeCount == 0 {
		return nil, fmt.Errorf("%w: unexpected MMDB metadata", ErrCorrupt)
	}
	db := &Database{reader: reader}
	for _, probe := range schemaProbes {
		loc, ok := db.lookupAddr(probe, "en")
		if ok && loc.CountryCode != "" && loc.ContinentCode != "" {
			return db, nil
		}
	}
	return nil, fmt.Errorf("%w: country/continent records do not decode", ErrCorrupt)
}

// Lookup resolves a bare IP, "IPv4:port", or "[IPv6]:port" target to a
// country/continent. Domains, URLs, zoned addresses, private/reserved
// addresses, and addresses absent from the database report false. lang is
// "zh-CN" or "en": a missing zh-CN name falls back to en and then to the code.
// A nil receiver is safe and reports false.
func (db *Database) Lookup(target string, lang string) (Location, bool) {
	if db == nil || db.reader == nil {
		return Location{}, false
	}
	addr, ok := parseTarget(target)
	if !ok {
		return Location{}, false
	}
	return db.lookupAddr(addr, lang)
}

// lookupAddr performs the actual query. The caller must already have checked
// db.reader, and the zone check deliberately happens before Unmap, which would
// silently drop it.
func (db *Database) lookupAddr(addr netip.Addr, lang string) (Location, bool) {
	if db == nil || db.reader == nil || !addr.IsValid() || addr.Zone() != "" {
		return Location{}, false
	}
	addr = addr.Unmap()
	if !publicAddress(addr) {
		return Location{}, false
	}
	var rec lookupRecord
	if err := db.reader.Lookup(net.IP(addr.AsSlice()), &rec); err != nil {
		return Location{}, false
	}
	if rec.Country.ISOCode == "" && rec.Continent.Code == "" {
		return Location{}, false
	}
	return Location{
		CountryCode:   rec.Country.ISOCode,
		Country:       localizedName(rec.Country.Names, lang, rec.Country.ISOCode),
		ContinentCode: rec.Continent.Code,
		Continent:     localizedName(rec.Continent.Names, lang, rec.Continent.Code),
	}, true
}

// parseTarget accepts only literal IPs, optionally followed by a numeric port.
// It never parses URLs and never resolves host names, so a proxy target such
// as "example.com:443" is not mistaken for an IP address.
func parseTarget(target string) (netip.Addr, bool) {
	target = strings.TrimSpace(target)
	if target == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(target); err == nil {
		return addr, addr.Zone() == ""
	}
	if ap, err := netip.ParseAddrPort(target); err == nil {
		addr := ap.Addr()
		return addr, addr.Zone() == ""
	}
	return netip.Addr{}, false
}

// publicAddress rejects addresses that must never be geolocated: private,
// loopback, link-local, multicast, unspecified, and reserved/special-purpose
// ranges.
func publicAddress(addr netip.Addr) bool {
	if !addr.IsValid() || !addr.IsGlobalUnicast() {
		return false
	}
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, prefix := range specialPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// localizedName resolves one name map without leaking the map: the requested
// language first, then en for zh-CN, then the stable code.
func localizedName(names map[string]string, lang string, code string) string {
	if lang == "" {
		lang = "en"
	}
	if name := names[lang]; name != "" {
		return name
	}
	if lang == "zh-CN" {
		if name := names["en"]; name != "" {
			return name
		}
	}
	return code
}

// checksumMatches compares data against a lowercase hex SHA-256 digest.
func checksumMatches(data []byte, want string) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == want
}
