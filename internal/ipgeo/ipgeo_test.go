package ipgeo

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// stockDir returns the committed fixture directory. Package tests run with the
// package directory as their working directory, so resource/ is two levels up.
func stockDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "resource")
	if _, err := os.Stat(filepath.Join(dir, dbFileName)); err != nil {
		t.Fatalf("stock database fixture is missing: %v", err)
	}
	return dir
}

func stockDatabaseBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stockDir(t), dbFileName))
	if err != nil {
		t.Fatalf("read stock database: %v", err)
	}
	return data
}

func stockArchiveBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stockDir(t), gzFileName))
	if err != nil {
		t.Fatalf("read stock archive: %v", err)
	}
	return data
}

func loadStock(t *testing.T) *Database {
	t.Helper()
	db, err := Load(stockDir(t))
	if err != nil {
		t.Fatalf("Load(stock) = %v, want success", err)
	}
	return db
}

// firstPublicTarget returns the first bundled probe that resolves, so tests
// that do not assert a specific country still run against real fixture data.
func firstPublicTarget(t *testing.T, db *Database) string {
	t.Helper()
	for _, target := range []string{
		"1.1.1.1",
		"8.8.8.8",
		"9.9.9.9",
		"2001:4860:4860::8888",
		"2606:4700:4700::1111",
	} {
		if _, ok := db.Lookup(target, "en"); ok {
			return target
		}
	}
	t.Fatal("no public probe resolved in the stock database")
	return ""
}

func TestVersionAndPinnedNames(t *testing.T) {
	if Version != "2026-11" {
		t.Fatalf("Version = %q, want 2026-11", Version)
	}
	if dbFileName != "dbip-country-lite-2026-11.mmdb" {
		t.Fatalf("dbFileName = %q", dbFileName)
	}
	if gzFileName != dbFileName+".gz" {
		t.Fatalf("gzFileName = %q", gzFileName)
	}
	if databaseSize != 8515063 || archiveSize != 4205904 {
		t.Fatalf("pinned sizes = %d/%d", databaseSize, archiveSize)
	}
	for name, sum := range map[string]string{"database": databaseSHA256, "archive": archiveSHA256} {
		if len(sum) != 64 {
			t.Fatalf("%s SHA-256 %q is not 32 bytes of hex", name, sum)
		}
	}
}

func TestLoadAndLookup(t *testing.T) {
	db := loadStock(t)
	if db == nil || db.reader == nil {
		t.Fatal("Load returned an empty database")
	}

	var v4 Location
	var v4OK bool
	for _, target := range []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"} {
		if loc, ok := db.Lookup(target, "en"); ok {
			v4, v4OK = loc, true
			break
		}
	}
	if !v4OK {
		t.Fatal("no public IPv4 probe resolved; fixture or address filtering is broken")
	}
	if v4.CountryCode == "" || v4.Country == "" || v4.ContinentCode == "" || v4.Continent == "" {
		t.Fatalf("incomplete IPv4 location: %+v", v4)
	}

	var v6OK bool
	for _, target := range []string{"2001:4860:4860::8888", "2606:4700:4700::1111", "2001:470:20::2"} {
		if loc, ok := db.Lookup(target, "en"); ok {
			if loc.CountryCode == "" || loc.ContinentCode == "" {
				t.Fatalf("incomplete IPv6 location for %s: %+v", target, loc)
			}
			v6OK = true
			break
		}
	}
	if !v6OK {
		t.Fatal("no public IPv6 probe resolved")
	}
}

func TestLookupLanguages(t *testing.T) {
	db := loadStock(t)
	target := firstPublicTarget(t, db)
	en, ok := db.Lookup(target, "en")
	if !ok {
		t.Fatalf("Lookup(%q, en) = false", target)
	}
	zh, ok := db.Lookup(target, "zh-CN")
	if !ok {
		t.Fatalf("Lookup(%q, zh-CN) = false", target)
	}
	if en.CountryCode != zh.CountryCode || en.ContinentCode != zh.ContinentCode {
		t.Fatalf("codes differ by language: en=%+v zh=%+v", en, zh)
	}
	if en.Country == "" || zh.Country == "" || en.Continent == "" || zh.Continent == "" {
		t.Fatalf("language lookup left empty names: en=%+v zh=%+v", en, zh)
	}
	// Names must come from the localized names maps, not the raw codes: the
	// release carries en and zh-CN names for the countries of the probes above.
	if en.Country == en.CountryCode || zh.Country == zh.CountryCode {
		t.Fatalf("country names fell back to codes: en=%+v zh=%+v", en, zh)
	}
	if en.Country == zh.Country {
		t.Fatalf("zh-CN name did not differ from en: %+v", en)
	}
	if en.Continent == en.ContinentCode || zh.Continent == zh.ContinentCode {
		t.Fatalf("continent names fell back to codes: en=%+v zh=%+v", en, zh)
	}
}

func TestLookupTargetForms(t *testing.T) {
	db := loadStock(t)
	resolved := 0
	for _, probes := range [][2]string{
		{"1.1.1.1", "1.1.1.1:443"},
		{"8.8.8.8", "8.8.8.8:53"},
		{"2001:4860:4860::8888", "[2001:4860:4860::8888]:443"},
	} {
		bare, ok := db.Lookup(probes[0], "en")
		if !ok {
			continue
		}
		resolved++
		withPort, ok := db.Lookup(probes[1], "en")
		if !ok || withPort != bare {
			t.Fatalf("Lookup(%q) = %+v,%v; want %q result %+v", probes[1], withPort, ok, probes[0], bare)
		}
	}
	if resolved == 0 {
		t.Fatal("no bundled target form resolved")
	}

	if plain, ok := db.Lookup("1.1.1.1", "en"); ok {
		mapped, mappedOK := db.Lookup("::ffff:1.1.1.1", "en")
		if !mappedOK || mapped != plain {
			t.Fatalf("IPv4-mapped lookup = %+v,%v; want %+v", mapped, mappedOK, plain)
		}
	}
}

func TestLookupRejectsNonAddresses(t *testing.T) {
	db := loadStock(t)
	for _, target := range []string{
		"",
		"   ",
		"example.com",
		"example.com:443",
		"http://1.1.1.1/",
		"https://1.1.1.1:443/",
		"1.2.3.4:notaport",
		"1.2.3.4:99999",
		"999.1.1.1",
		"1.2.3",
		"1.1.1.1:443/path",
		"[::1]",
	} {
		if loc, ok := db.Lookup(target, "en"); ok {
			t.Errorf("Lookup(%q) = %+v, true; want false", target, loc)
		}
	}
}

func TestLookupRejectsNonPublic(t *testing.T) {
	db := loadStock(t)
	for _, target := range []string{
		"0.0.0.0",
		"10.0.0.1",
		"100.64.0.1",
		"127.0.0.1",
		"169.254.1.1",
		"172.16.0.1",
		"192.0.0.1",
		"192.0.2.1",
		"192.168.1.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"::",
		"::1",
		"100::1",
		"2001:db8::1",
		"fc00::1",
		"fe80::1",
		"ff02::1",
		"2001:4860:4860::8888%lo0",
		"[2001:4860:4860::8888%lo0]:443",
	} {
		if loc, ok := db.Lookup(target, "en"); ok {
			t.Errorf("Lookup(%q) = %+v, true; want false for a non-public or zoned address", target, loc)
		}
	}
}

func TestLookupNilReceiver(t *testing.T) {
	var nilDB *Database
	if loc, ok := nilDB.Lookup("1.1.1.1", "en"); ok {
		t.Fatalf("nil Database.Lookup = %+v, true; want false", loc)
	}
	var zero Database
	if loc, ok := zero.Lookup("1.1.1.1", "en"); ok {
		t.Fatalf("zero Database.Lookup = %+v, true; want false", loc)
	}
}

func TestLocalizedNameFallback(t *testing.T) {
	cases := []struct {
		name  string
		names map[string]string
		lang  string
		code  string
		want  string
	}{
		{"zh-CN present", map[string]string{"en": "Germany", "zh-CN": "德国"}, "zh-CN", "DE", "德国"},
		{"zh-CN falls back to en", map[string]string{"en": "Germany"}, "zh-CN", "DE", "Germany"},
		{"zh-CN falls back to code", map[string]string{}, "zh-CN", "DE", "DE"},
		{"en present", map[string]string{"en": "Germany"}, "en", "DE", "Germany"},
		{"en falls back to code", map[string]string{"zh-CN": "德国"}, "en", "DE", "DE"},
		{"empty lang uses en", map[string]string{"en": "Germany"}, "", "DE", "Germany"},
		{"nil map uses code", nil, "zh-CN", "DE", "DE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := localizedName(tc.names, tc.lang, tc.code); got != tc.want {
				t.Fatalf("localizedName(%v, %q, %q) = %q, want %q", tc.names, tc.lang, tc.code, got, tc.want)
			}
		})
	}
}

func TestLoadMissing(t *testing.T) {
	for _, dir := range []string{"", t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		db, err := Load(dir)
		if db != nil || err == nil {
			t.Fatalf("Load(%q) = %v, %v; want nil database and an error", dir, db, err)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Load(%q) error = %v; want errors.Is(err, os.ErrNotExist)", dir, err)
		}
	}
}

func TestLoadRejectsInvalidFiles(t *testing.T) {
	stock := stockDatabaseBytes(t)
	cases := []struct {
		name  string
		write func(t *testing.T, dir string)
	}{
		{"truncated", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, dbFileName), stock[:1000], 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"oversized", func(t *testing.T, dir string) {
			data := append(append([]byte(nil), stock...), 0)
			if err := os.WriteFile(filepath.Join(dir, dbFileName), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"checksum mismatch", func(t *testing.T, dir string) {
			data := append([]byte(nil), stock...)
			data[len(data)/2] ^= 0xFF
			if err := os.WriteFile(filepath.Join(dir, dbFileName), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"path is a directory", func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, dbFileName), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.write(t, dir)
			db, err := Load(dir)
			if db != nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("Load = %v, %v; want nil database and ErrCorrupt", db, err)
			}
		})
	}
}

func TestLoadRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, dbFileName)
	if err := os.Symlink(filepath.Join(stockDir(t), dbFileName), link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	db, err := Load(dir)
	if db != nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Load(symlink) = %v, %v; want nil database and ErrCorrupt", db, err)
	}
}

func TestLoadRepeatedAndConcurrentLookups(t *testing.T) {
	dir := stockDir(t)
	first, err := Load(dir)
	if err != nil {
		t.Fatalf("first Load = %v", err)
	}
	second, err := Load(dir)
	if err != nil {
		t.Fatalf("second Load = %v", err)
	}
	target := firstPublicTarget(t, first)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(db *Database) {
			defer wg.Done()
			if loc, ok := db.Lookup(target, "zh-CN"); !ok || loc.CountryCode == "" {
				t.Errorf("concurrent Lookup(%q) = %+v, %v", target, loc, ok)
			}
		}([]*Database{first, second}[i%2])
	}
	wg.Wait()
}
