package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"weak"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/desktop/uikit"
	"gorequest/internal/ipgeo"
)

// GR60 offline IP geolocation. Lookups use the pinned DB-IP Lite database
// loaded from the app's private config directory; nothing here opens a socket
// unless the user explicitly clicks Download.

const gr60GeoCacheMax = 512

// gr60GeoState is the controller-owned geolocation state. Every field is read
// and written on the owning window's UI thread; the loaded *ipgeo.Database is
// immutable and safe for concurrent lookups.
type gr60GeoState struct {
	attempted   bool
	db          *ipgeo.Database
	loading     bool
	loadFailed  bool
	missing     bool
	noDir       bool
	downloading bool
	cancel      context.CancelFunc
	generation  int
	loadGen     int
	staleLoads  int
	cache       map[string]string
	cacheLang   language
}

// gr60CaptureDataDir resolves a private capture data directory beside the app
// config file. Production resolves to <UserConfigDir>/GoRequest/<name>; a
// manager whose config lives in a temp directory keeps tests and temporary
// runs out of the real user profile.
func (a *App) gr60CaptureDataDir(name string) string {
	if a != nil && a.mgr != nil && a.mgr.cfg != nil && a.mgr.cfg.path != "" {
		return filepath.Join(filepath.Dir(a.mgr.cfg.path), name)
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "GoRequest", name)
}

func (a *App) gr60GeoDir(ctrl *gr53CaptureController) string {
	if ctrl != nil && ctrl.geoDirFn != nil {
		return ctrl.geoDirFn()
	}
	return a.gr60CaptureDataDir("ipgeo")
}

// gr60EnsureGeoLoaded makes one asynchronous attempt to load the installed
// database when the capture page is first entered. A missing database stays
// offline; only GR60CaptureDownloadGeo starts a network request.
func (a *App) gr60EnsureGeoLoaded() {
	if a == nil || a.closed || a.win == nil || a.win.IsDestroyed() {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.geo.attempted || ctrl.geo.db != nil || ctrl.geo.downloading {
		return
	}
	ctrl.geo.attempted = true
	dir := a.gr60GeoDir(ctrl)
	if dir == "" {
		ctrl.geo.noDir = true
		return
	}
	load := ctrl.geoLoadFn
	if load == nil {
		load = ipgeo.Load
	}
	ctrl.geo.loading = true
	ctrl.geo.loadFailed = false
	ctrl.geo.loadGen++
	gen := ctrl.geo.loadGen
	ownerKey, win := weak.Make(a), a.win
	go func() {
		db, err := load(dir)
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win || win.IsDestroyed() {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil || c.destroyed {
				return
			}
			if c.geo.loadGen != gen {
				// A download (or a later load) superseded this attempt. Count
				// the drop so tests can observe that the stale result really
				// returned after the newer operation took over.
				c.geo.staleLoads++
				return
			}
			c.geo.loading = false
			if err != nil || db == nil {
				c.geo.missing = errors.Is(err, os.ErrNotExist)
				c.geo.loadFailed = !c.geo.missing
				return
			}
			c.geo.db = db
			c.geo.loadFailed = false
			c.geo.missing = false
			c.geo.cache = nil
		})
	}()
}

// GR60CaptureDownloadGeo downloads and installs the pinned database when the
// user asks for it. Duplicate clicks are ignored; the download can be canceled
// and a failure can be retried.
func (a *App) GR60CaptureDownloadGeo() {
	if a == nil || a.closed {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.geo.downloading {
		return
	}
	dir := a.gr60GeoDir(ctrl)
	if dir == "" {
		ctrl.geo.noDir = true
		return
	}
	download := ctrl.geoDownloadFn
	if download == nil {
		download = ipgeo.Download
	}
	ctx, cancel := context.WithCancel(context.Background())
	ctrl.geo.generation++
	gen := ctrl.geo.generation
	// A running first-load attempt is superseded by the explicit download;
	// invalidate its generation so its late result cannot overwrite the
	// downloaded database or leave a stale loading state.
	ctrl.geo.loadGen++
	ctrl.geo.loading = false
	ctrl.geo.downloading = true
	ctrl.geo.cancel = cancel
	ctrl.geo.loadFailed = false
	ownerKey, win := weak.Make(a), a.win
	m := a.gr53CaptureMsg()
	go func() {
		db, err := download(ctx, dir)
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win || win.IsDestroyed() {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil || c.destroyed || c.geo.generation != gen {
				return
			}
			c.geo.downloading = false
			c.geo.cancel = nil
			if err != nil || db == nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				c.geo.missing = false
				c.geo.loadFailed = true
				owner.status = m.GeoDownloadFailed
				owner.gr59FeedbackOnUI(m.GeoDownloadFailed, "", "error")
				return
			}
			c.geo.db = db
			c.geo.attempted = true
			c.geo.missing = false
			c.geo.loadFailed = false
			c.geo.cache = nil
			owner.status = m.GeoDownloadSuccess
			owner.gr59FeedbackOnUI(m.GeoDownloadSuccess, "", "success")
		})
	}()
}

// GR60CaptureCancelGeoDownload cancels an in-flight database download.
func (a *App) GR60CaptureCancelGeoDownload() {
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.geo.cancel == nil {
		return
	}
	ctrl.geo.cancel()
	ctrl.geo.cancel = nil
	ctrl.geo.generation++
	ctrl.geo.downloading = false
}

// gr60CancelGeo abandons any in-flight download when the page's window closes.
func (c *gr53CaptureController) gr60CancelGeo() {
	if c == nil {
		return
	}
	// A close also invalidates any in-flight first load.
	c.geo.loadGen++
	c.geo.loading = false
	if c.geo.cancel == nil {
		return
	}
	c.geo.cancel()
	c.geo.cancel = nil
	c.geo.generation++
	c.geo.downloading = false
}

func (a *App) gr60GeoLanguage() language {
	if a != nil && a.mgr != nil && a.mgr.cfg != nil {
		return parseLanguage(string(a.mgr.cfg.language()))
	}
	return defaultLanguage()
}

// gr60GeoForTarget returns the localized country/continent line for a record
// target or packet endpoint. Domains, URLs, private addresses, and misses
// report "". Results are cached per target and language, bounded, and the
// cache is dropped when the database or language changes.
func (a *App) gr60GeoForTarget(ctrl *gr53CaptureController, target string) string {
	if ctrl == nil || ctrl.geo.db == nil || strings.TrimSpace(target) == "" {
		return ""
	}
	lang := a.gr60GeoLanguage()
	if ctrl.geo.cacheLang != lang {
		ctrl.geo.cache = nil
		ctrl.geo.cacheLang = lang
	}
	if ctrl.geo.cache == nil {
		ctrl.geo.cache = make(map[string]string, gr60GeoCacheMax)
	}
	key := target + "\x00" + string(lang)
	if got, ok := ctrl.geo.cache[key]; ok {
		return got
	}
	text := ""
	if loc, found := ctrl.geo.db.Lookup(target, string(lang)); found {
		text = gr60FormatLocation(loc)
	}
	if len(ctrl.geo.cache) >= gr60GeoCacheMax {
		ctrl.geo.cache = make(map[string]string, gr60GeoCacheMax)
	}
	ctrl.geo.cache[key] = text
	return text
}

// gr60FormatLocation renders the country, ISO code, continent, and continent
// code without inventing missing values.
func gr60FormatLocation(loc ipgeo.Location) string {
	country := strings.TrimSpace(loc.Country)
	if country == "" {
		country = strings.TrimSpace(loc.CountryCode)
	}
	if country != "" && loc.CountryCode != "" && loc.Country != "" {
		country = fmt.Sprintf("%s (%s)", loc.Country, loc.CountryCode)
	}
	continent := strings.TrimSpace(loc.Continent)
	if continent == "" {
		continent = strings.TrimSpace(loc.ContinentCode)
	}
	if continent != "" && loc.ContinentCode != "" && loc.Continent != "" {
		continent = fmt.Sprintf("%s (%s)", loc.Continent, loc.ContinentCode)
	}
	parts := make([]string, 0, 2)
	if country != "" {
		parts = append(parts, country)
	}
	if continent != "" {
		parts = append(parts, continent)
	}
	return strings.Join(parts, " · ")
}

// gr60RenderCaptureGeoSection draws the database status, download control and
// required DB-IP attribution inside the capture settings sheet.
func (a *App) gr60RenderCaptureGeoSection(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	if ctrl == nil {
		return
	}
	ui.Column(c).FillWidth().Gap(6).Padding(10).Background(p.Sidebar).Radius(8).
		BorderWidth(1).BorderColor(p.Hairline).Children(func() {
		ui.Text(c, m.GeoTitle).FontSize(12).FontWeight(700).TextColor(p.Text)
		ui.Text(c, fmt.Sprintf(m.GeoVersionFmt, ipgeo.Version)).Font("monospace").FontSize(11).TextColor(p.Muted)
		switch {
		case ctrl.geo.db != nil:
			ui.Text(c, m.GeoReadyFmt).FontSize(11).TextColor(p.Success)
		case ctrl.geo.noDir:
			ui.Text(c, m.GeoNoDirectory).FontSize(11).TextColor(p.Warning)
		case ctrl.geo.downloading:
			ui.Text(c, m.GeoDownloading).FontSize(11).TextColor(p.Muted)
		case ctrl.geo.loading:
			ui.Text(c, m.GeoLoading).FontSize(11).TextColor(p.Muted)
		case ctrl.geo.loadFailed:
			ui.Text(c, m.GeoLoadFailed).FontSize(11).TextColor(p.Warning)
		default:
			ui.Text(c, m.GeoMissing).FontSize(11).TextColor(p.Muted)
		}
		ui.Row(c).Gap(6).Children(func() {
			switch {
			case ctrl.geo.downloading:
				if uikit.ActionCursor(ui.Button(c, m.GeoCancelDownload)).Clicked() {
					a.GR60CaptureCancelGeoDownload()
				}
			case ctrl.geo.db == nil:
				// Retry uses the same explicit download action; a failed load
				// or a missing file both land here.
				if uikit.ActionCursor(ui.Button(c, m.GeoDownload).Disabled(ctrl.geo.noDir)).Clicked() {
					a.GR60CaptureDownloadGeo()
				}
			}
		})
		ui.Text(c, m.GeoAttribution).FontSize(11).TextColor(p.Muted)
		ui.Text(c, m.GeoLicense).FontSize(11).TextColor(p.Muted)
	})
}
