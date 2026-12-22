package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"gorequest/internal/capture"
	"gorequest/internal/core"
)

const (
	configDirName     = "GoRequest"
	configFileName    = "config.json"
	maxRecentProjects = 25
)

// recentProject is one entry of the recently opened project list. Only the
// normalized project root path and a display name are kept; nothing about the
// project's requests or secrets is stored here.
type recentProject struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// appConfig is the minimal local configuration, kept in the user's config
// directory so that recent projects, the last active project, the startup
// restore preference and a personal appearance preference never land in a
// Git-tracked project file.
//
// The three older fields keep their names and meanings, so a config written by
// a previous build still loads: unknown-to-the-old-build fields are simply
// absent and take their defaults (see restoreLastEnabled).
type appConfig struct {
	Appearance string `json:"appearance,omitempty"`
	// Language is the interface language ("zh-CN" or "en"). An absent value (a
	// new install or a config written by an older build) defaults to Simplified
	// Chinese, so old configs keep loading with no migration needed.
	Language string `json:"language,omitempty"`
	// LastProject is the normalized root of the project that was most recently
	// opened or activated. It is written only after a successful open or
	// activation, so a failed open never clobbers the last good value, and it
	// is cleared or moved when that project is closed, so a restart does not
	// reopen a project the user explicitly returned from.
	LastProject string `json:"lastProject,omitempty"`
	// RestoreLast controls whether startup reopens LastProject. It is stored as
	// a pointer so an old config without the field means "unset" (default on)
	// while an explicit false is preserved.
	RestoreLast    *bool           `json:"restoreLastProject,omitempty"`
	RecentProjects []recentProject `json:"recentProjects,omitempty"`

	// Window geometry and the sidebar width last used, restored per launch so the
	// workbench reopens where the user left it. Zero means "use the default".
	WindowWidth  int     `json:"windowWidth,omitempty"`
	WindowHeight int     `json:"windowHeight,omitempty"`
	NavWidth     float32 `json:"navWidth,omitempty"`
	// BuildPct is the build/response split percentage last used by the user
	// (§7). A value outside 20–86 means "no recorded preference", so the
	// default 55 applies.
	BuildPct float32 `json:"buildPct,omitempty"`

	// History holds local request-history preferences. History itself always
	// lives outside the project; this block only controls how much is captured
	// and how long one project's file is kept.
	History historyPrefs `json:"history,omitempty"`

	// Capture holds the GR60 capture workspace preferences. They are separate
	// from the request history block above so the two features never overwrite
	// each other's choices.
	Capture capturePrefs `json:"capture,omitempty"`
}

// capturePrefs are the GR60 capture workspace preferences. Both default to the
// safe false value: no automatic capture-history writes, and flow details stay
// docked in the capture page instead of opening a large window.
type capturePrefs struct {
	// AutoSaveHistory enables saving the final state of every live capture
	// session to local history when it stops (or the window closes).
	AutoSaveHistory *bool `json:"autoSaveHistory,omitempty"`
	// InspectModal remembers whether flow details open in a large window
	// instead of the docked lower panel.
	InspectModal *bool `json:"inspectModal,omitempty"`
	// Mode remembers the last capture mode the user selected explicitly. It is
	// one of the stable capture.Mode values ("proxy", "tun", "passive") and only
	// seeds the draft mode of a new capture controller: it never starts a
	// session. An absent, empty or unknown value falls back to proxy, so an old
	// config keeps loading without a migration save.
	Mode string `json:"mode,omitempty"`
}

// historyPrefs are optional; an absent block keeps the safe defaults (redacted
// metadata snapshots on, bodies off, full unredacted capture off, 90-day retention).
type historyPrefs struct {
	Snapshots *bool `json:"snapshots,omitempty"`
	Bodies    *bool `json:"bodies,omitempty"`
	// FullCapture opts into saving complete, unredacted request/response data
	// (URLs, headers, lossless binary & large bodies, and error messages).
	FullCapture *bool `json:"fullCapture,omitempty"`
	// RetentionDays is 30, 90 or 365, or -1 for "keep until the record/byte
	// cap removes it". An absent or invalid value means 90 days.
	RetentionDays int `json:"retentionDays,omitempty"`
}

// configStore reads and writes appConfig atomically. A store with an empty path
// works in memory only, so the app still runs when no config directory is
// available; load and save never fail the app.
type configStore struct {
	path string
	cfg  appConfig
}

// configFilePath returns the default config file under the OS config dir, or ""
// when the platform cannot provide one.
func configFilePath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, configDirName, configFileName)
}

func newConfigStore(path string) *configStore {
	s := &configStore{path: path}
	s.load()
	return s
}

func (s *configStore) load() {
	if s.path == "" {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	// A malformed config is ignored rather than fatal; the app starts fresh.
	_ = json.Unmarshal(data, &s.cfg)
}

func (s *configStore) save() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path)
}

// appearance returns the stored appearance choice ("", "System", "Light" or
// "Dark"); "" follows the system.
func (s *configStore) appearance() string { return s.cfg.Appearance }

func (s *configStore) setAppearance(v string) {
	s.cfg.Appearance = v
	_ = s.save()
}

// language returns the stored interface language, defaulting to Simplified
// Chinese for an absent, empty or unsupported value (backward compatible with
// configs written before language support existed).
func (s *configStore) language() language { return parseLanguage(s.cfg.Language) }

// setLanguage persists the interface language choice.
func (s *configStore) setLanguage(l language) {
	s.cfg.Language = string(parseLanguage(string(l)))
	_ = s.save()
}

// windowSize returns the last saved project-window size, or the defaults
// (1320×860) when none has been recorded.
func (s *configStore) windowSize() (int, int) {
	w, h := s.cfg.WindowWidth, s.cfg.WindowHeight
	if w <= 0 || h <= 0 {
		return 1320, 860
	}
	return w, h
}

func (s *configStore) setWindowSize(w, h int) {
	if w <= 0 || h <= 0 || (s.cfg.WindowWidth == w && s.cfg.WindowHeight == h) {
		return
	}
	s.cfg.WindowWidth, s.cfg.WindowHeight = w, h
	_ = s.save()
}

// buildPct returns the recorded build/response split percentage, or the 55
// default when no valid preference has been saved (§7).
func (s *configStore) buildPct() float32 {
	if s.cfg.BuildPct < minBuildPct || s.cfg.BuildPct > maxBuildPct {
		return defaultBuildPct
	}
	return s.cfg.BuildPct
}

// setBuildPct remembers a split percentage. Values outside the usable range
// are ignored, so a transient bad layout never poisons the saved preference.
func (s *configStore) setBuildPct(v float32) {
	if v < minBuildPct || v > maxBuildPct || s.cfg.BuildPct == v {
		return
	}
	s.cfg.BuildPct = v
	_ = s.save()
}

// historySaveSnapshots reports whether redacted request/response metadata is
// captured. An absent preference defaults to on; only an explicit false turns
// it off.
func (s *configStore) historySaveSnapshots() bool {
	return s.cfg.History.Snapshots == nil || *s.cfg.History.Snapshots
}

func (s *configStore) setHistorySaveSnapshots(v bool) {
	b := v
	s.cfg.History.Snapshots = &b
	_ = s.save()
}

// historySaveBodies reports whether redacted, size-limited bodies are included
// in snapshots. The default is off: history stores metadata, not payloads.
func (s *configStore) historySaveBodies() bool {
	return s.cfg.History.Bodies != nil && *s.cfg.History.Bodies
}

func (s *configStore) setHistorySaveBodies(v bool) {
	b := v
	s.cfg.History.Bodies = &b
	_ = s.save()
}

// historyFullCapture reports whether unredacted, full-size request/response
// history capture is enabled. Absent or false keeps the safe redacted default.
func (s *configStore) historyFullCapture() bool {
	return s != nil && s.cfg.History.FullCapture != nil && *s.cfg.History.FullCapture
}

func (s *configStore) setHistoryFullCapture(v bool) {
	if s == nil {
		return
	}
	b := v
	s.cfg.History.FullCapture = &b
	_ = s.save()
}

// historyRetentionDays returns the configured retention in days (-1 forever).
// Unknown values fall back to 90 days rather than silently keeping data
// forever.
func (s *configStore) historyRetentionDays() int {
	switch s.cfg.History.RetentionDays {
	case -1, 30, 90, 365:
		return s.cfg.History.RetentionDays
	default:
		return 90
	}
}

func (s *configStore) setHistoryRetentionDays(days int) {
	switch days {
	case -1, 30, 90, 365:
	default:
		days = 90
	}
	if s.cfg.History.RetentionDays == days {
		return
	}
	s.cfg.History.RetentionDays = days
	_ = s.save()
}

// captureAutoSaveHistory reports whether stopping or closing a live capture
// session should save it to local capture history. Absent or false keeps the
// default of never writing capture data without an explicit action.
func (s *configStore) captureAutoSaveHistory() bool {
	return s != nil && s.cfg.Capture.AutoSaveHistory != nil && *s.cfg.Capture.AutoSaveHistory
}

func (s *configStore) setCaptureAutoSaveHistory(v bool) {
	if s == nil {
		return
	}
	if s.cfg.Capture.AutoSaveHistory != nil && *s.cfg.Capture.AutoSaveHistory == v {
		return
	}
	b := v
	s.cfg.Capture.AutoSaveHistory = &b
	_ = s.save()
}

// captureInspectModal reports whether flow details open in a large window.
// Absent or false keeps the original docked lower panel.
func (s *configStore) captureInspectModal() bool {
	return s != nil && s.cfg.Capture.InspectModal != nil && *s.cfg.Capture.InspectModal
}

func (s *configStore) setCaptureInspectModal(v bool) {
	if s == nil {
		return
	}
	if s.cfg.Capture.InspectModal != nil && *s.cfg.Capture.InspectModal == v {
		return
	}
	b := v
	s.cfg.Capture.InspectModal = &b
	_ = s.save()
}

// captureMode returns the last explicitly selected capture mode. An absent,
// empty or unknown value (a new install, an old config, or a value written by
// a newer build) safely falls back to proxy. Reading never rewrites the file
// and never starts a session; the value only seeds a new controller's draft.
func (s *configStore) captureMode() capture.Mode {
	if s != nil {
		if mode := capture.Mode(s.cfg.Capture.Mode); mode == capture.ModeProxy ||
			mode == capture.ModeTUN || mode == capture.ModePassive {
			return mode
		}
	}
	return capture.ModeProxy
}

// setCaptureMode remembers an explicit user mode choice. Only the three stable
// capture.Mode constants are persisted; an unknown mode is ignored instead of
// being written, and re-selecting the stored mode leaves the file untouched.
// A failed save keeps the in-memory value, so the draft switch still works for
// the current launch; nothing here claims the value reached the disk.
func (s *configStore) setCaptureMode(mode capture.Mode) {
	if s == nil {
		return
	}
	switch mode {
	case capture.ModeProxy, capture.ModeTUN, capture.ModePassive:
	default:
		return
	}
	if s.cfg.Capture.Mode == string(mode) {
		return
	}
	s.cfg.Capture.Mode = string(mode)
	_ = s.save()
}

// navWidth returns the last saved sidebar width, or the 260 default.
func (s *configStore) navWidth() float32 {
	if s.cfg.NavWidth < 220 || s.cfg.NavWidth > 380 {
		return 260
	}
	return s.cfg.NavWidth
}

func (s *configStore) setNavWidth(v float32) {
	if v < 220 || v > 380 || s.cfg.NavWidth == v {
		return
	}
	s.cfg.NavWidth = v
	_ = s.save()
}

// lastProject returns the normalized root of the most recently opened or
// activated project, or "" when none has been recorded.
func (s *configStore) lastProject() string { return s.cfg.LastProject }

// setLastProject records path as the last active project. It is called only on
// a successful open or activation, so a failed open leaves the previous value
// intact. It does not itself touch the recent list.
func (s *configStore) setLastProject(path string) {
	if path == "" || s.cfg.LastProject == path {
		return
	}
	s.cfg.LastProject = path
	_ = s.save()
}

// clearLastProject forgets the last active project, so the next launch shows
// the project chooser instead of reopening it. This is what "close project /
// return to project selection" uses.
func (s *configStore) clearLastProject() {
	if s.cfg.LastProject == "" {
		return
	}
	s.cfg.LastProject = ""
	_ = s.save()
}

// restoreLastEnabled reports whether startup should reopen the last project.
// An unset preference (a new install, or an old config without the field)
// defaults to enabled; an explicit false turns it off.
func (s *configStore) restoreLastEnabled() bool {
	return s.cfg.RestoreLast == nil || *s.cfg.RestoreLast
}

func (s *configStore) setRestoreLast(v bool) {
	b := v
	s.cfg.RestoreLast = &b
	_ = s.save()
}

// removeRecent drops a recent project entry (used when the user closes a
// project and it should no longer be offered as a recent, while a stale path
// can also simply stay and be reported on next click). It keeps the list
// capped and preserves order.
func (s *configStore) removeRecent(path string) {
	if path == "" {
		return
	}
	kept := make([]recentProject, 0, len(s.cfg.RecentProjects))
	for _, rp := range s.cfg.RecentProjects {
		if rp.Path != path {
			kept = append(kept, rp)
		}
	}
	if len(kept) == len(s.cfg.RecentProjects) {
		return
	}
	s.cfg.RecentProjects = kept
	_ = s.save()
}

// recent returns a copy of the recent project list, newest first.
func (s *configStore) recent() []recentProject {
	out := make([]recentProject, len(s.cfg.RecentProjects))
	copy(out, s.cfg.RecentProjects)
	return out
}

// addRecent records path as recently opened, moving an existing entry to the
// front instead of duplicating it, and caps the list.
func (s *configStore) addRecent(path, name string) {
	if path == "" {
		return
	}
	next := []recentProject{{Path: path, Name: name}}
	for _, rp := range s.cfg.RecentProjects {
		if rp.Path == path {
			continue
		}
		next = append(next, rp)
	}
	if len(next) > maxRecentProjects {
		next = next[:maxRecentProjects]
	}
	s.cfg.RecentProjects = next
	_ = s.save()
}

// setRecentName updates the display name of an already stored project path.
func (s *configStore) setRecentName(path, name string) {
	changed := false
	for i := range s.cfg.RecentProjects {
		if s.cfg.RecentProjects[i].Path == path && s.cfg.RecentProjects[i].Name != name {
			s.cfg.RecentProjects[i].Name = name
			changed = true
		}
	}
	if changed {
		_ = s.save()
	}
}

// normalizeProjectPath resolves a user-supplied path to the canonical project
// root directory (the folder that contains .gorequest/), resolving symlinks so
// that "." and an absolute path to the same project compare equal.
func normalizeProjectPath(path string) (string, error) {
	gq, err := core.LocateProjectDir(path)
	if err != nil {
		return "", err
	}
	root := filepath.Dir(gq)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return filepath.Clean(root), nil
}

// displayPath shortens a path under the user's home directory with "~" so that
// long secondary labels stay readable in a narrow sidebar.
func displayPath(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}
