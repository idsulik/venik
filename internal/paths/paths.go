// Package paths resolves per-user storage directories for supported platforms.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

// XDG returns an absolute XDG directory, ignoring invalid relative overrides.
func XDG(home string, getenv func(string) string, key, fallback string) string {
	if p := getenv(key); filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(home, fallback)
}

func dir(key, fallback, darwin string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, darwin, "venik"), nil
	}
	return filepath.Join(XDG(home, os.Getenv, key, fallback), "venik"), nil
}

func ConfigDir() (string, error) {
	return dir("XDG_CONFIG_HOME", ".config", "Library/Application Support")
}

func DataDir() (string, error) {
	return dir("XDG_DATA_HOME", ".local/share", "Library/Application Support")
}

func LogDir() (string, error) {
	return dir("XDG_STATE_HOME", ".local/state", "Library/Logs")
}
