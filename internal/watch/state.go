// Package watch implements low-space checks, notification debouncing,
// desktop notifications and background scheduler file generation.
package watch

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// State remembers when each alert key last fired. It lives next to the DB
// (watch-state.json) so VENIK_DB also relocates it.
type State struct {
	path         string
	LastNotified map[string]time.Time `json:"last_notified"`
}

// LoadState reads the state file next to dbPath (missing file = empty state).
func LoadState(dbPath string) (*State, error) {
	s := &State{path: filepath.Join(filepath.Dir(dbPath), "watch-state.json"), LastNotified: map[string]time.Time{}}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	if s.LastNotified == nil {
		s.LastNotified = map[string]time.Time{}
	}
	return s, nil
}

// Due reports whether key may fire now given the cooldown, and when it last fired.
func (s *State) Due(key string, cooldown time.Duration, now time.Time) (bool, time.Time) {
	last, ok := s.LastNotified[key]
	return !ok || now.Sub(last) >= cooldown, last
}

// Mark records that key fired at now.
func (s *State) Mark(key string, now time.Time) { s.LastNotified[key] = now }

// Save writes the state atomically.
func (s *State) Save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
