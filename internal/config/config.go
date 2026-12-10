// Package config loads optional user defaults from a JSON file.
//
// Location: $VENIK_CONFIG, else the platform user configuration directory.
// A missing file is not an error. Command-line flags always win.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/idsulik/venik/internal/paths"
)

// Config holds defaults. Sizes and durations are strings ("100M", "6h").
type Config struct {
	MinSize       string   `json:"min_size,omitempty"`
	SaveThreshold string   `json:"save_threshold,omitempty"`
	Excludes      []string `json:"excludes,omitempty"`
	AlwaysSave    bool     `json:"always_save,omitempty"`
	Depth         *int     `json:"depth,omitempty"`
	Top           *int     `json:"top,omitempty"`
	Watch         Watch    `json:"watch"`
	Schedule      Schedule `json:"schedule"`
	Suggest       Suggest  `json:"suggest"`
	Explain       Explain  `json:"explain"`
}

// Explain configures `venik scan --explain`.
type Explain struct {
	Client string `json:"client,omitempty"` // auto (default), claude or codex
	Model  string `json:"model,omitempty"`  // default: the client's default model
}

// Suggest configures `venik suggest`.
type Suggest struct {
	// Rules are user declarative rules (same schema as the built-in ones;
	// validated by the suggest package). A rule with a built-in id replaces it.
	Rules        []json.RawMessage `json:"rules,omitempty"`
	Disable      []string          `json:"disable,omitempty"`       // rule ids to skip
	ProjectRoots []string          `json:"project_roots,omitempty"` // for project dependency dirs; default ~/Development or ~
	// DepsFresh and DepsOld split project dependency dirs by how long the
	// project was untouched: active (< fresh), idle, old (>= old). Durations
	// like "14d"; defaults 14d and 60d.
	DepsFresh string `json:"deps_fresh,omitempty"`
	DepsOld   string `json:"deps_old,omitempty"`
	// SessionsOlder: AI CLI session transcripts older than this are
	// reported, e.g. "30d" (default).
	SessionsOlder string `json:"sessions_older,omitempty"`
	// WorktreeRoots are scanned for git worktrees; default ~/Development (if
	// it exists) and platform temporary locations.
	WorktreeRoots []string `json:"worktree_roots,omitempty"`
}

// Watch holds defaults for `venik watch check`.
type Watch struct {
	Threshold string `json:"threshold,omitempty"` // free-space alarm level, e.g. "5G"
	Path      string `json:"path,omitempty"`      // volume to check, e.g. "/"
	Cooldown  string `json:"cooldown,omitempty"`  // e.g. "6h"
	OnLow     string `json:"on_low,omitempty"`    // notify|scan|both
	ScanRoot  string `json:"scan_root,omitempty"` // root scanned when on_low includes scan
	Interval  string `json:"interval,omitempty"`  // background check interval, e.g. "30m"
}

// Schedule holds defaults for the daily snapshot job.
type Schedule struct {
	Roots     []string `json:"roots,omitempty"`      // default: platform home/temp locations
	At        string   `json:"at,omitempty"`         // "HH:MM", default 03:00
	GrowAlert string   `json:"grow_alert,omitempty"` // per-day growth alarm, default 5G
}

// Defaults applied when neither config nor flags specify a value.
const (
	DefaultMinSize       = "100M"
	DefaultSaveThreshold = "50M"
	DefaultThreshold     = "5G"
	DefaultCooldown      = "6h"
	DefaultInterval      = "30m"
	DefaultAt            = "03:00"
	DefaultGrowAlert     = "5G"
)

// DefaultRoots are scanned by the scheduled snapshot job.
var DefaultRoots = defaultRoots()

func defaultRoots() []string {
	if runtime.GOOS == "linux" {
		return []string{"~", os.TempDir()}
	}
	return []string{"~", "/private/tmp", "/private/var/folders"}
}

// Path returns the config file location.
func Path() (string, error) {
	if p := os.Getenv("VENIK_CONFIG"); p != "" {
		return filepath.Abs(p)
	}
	dir, err := paths.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// Load reads the config; a missing file yields an empty Config.
func Load() (*Config, string, error) {
	p, err := Path()
	if err != nil {
		return nil, "", err
	}
	c := &Config{}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return c, p, nil
	}
	if err != nil {
		return nil, p, err
	}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, p, fmt.Errorf("parse %s: %w", p, err)
	}
	return c, p, nil
}

// Or returns v if non-empty, else def.
func Or(v, def string) string {
	if v != "" {
		return v
	}
	return def
}

// ExpandHome replaces a leading "~" with the home directory.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}
