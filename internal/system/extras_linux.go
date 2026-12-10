package system

import (
	"context"
	"os"
	"path/filepath"

	"github.com/idsulik/venik/internal/paths"
)

func LocalSnapshots(context.Context) TMSnapshots {
	return TMSnapshots{Names: []string{}, Note: "Time Machine is only available on macOS"}
}

func CheckFDA() FDAStatus {
	return FDAStatus{Denied: []string{}, Checked: []string{}}
}

func permissionNote() string { return "permission denied (check file permissions and ownership)" }

func knownLocations() []locSpec {
	home, _ := os.UserHomeDir()
	return []locSpec{
		{"tmp", os.TempDir()},
		{"user caches", paths.XDG(home, os.Getenv, "XDG_CACHE_HOME", ".cache")},
		{"trash", filepath.Join(paths.XDG(home, os.Getenv, "XDG_DATA_HOME", ".local/share"), "Trash")},
		{"downloads", filepath.Join(home, "Downloads")},
	}
}
