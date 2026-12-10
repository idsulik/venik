package system

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func permissionNote() string { return "permission denied (Full Disk Access needed?)" }

func LocalSnapshots(ctx context.Context) TMSnapshots {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmutil", "listlocalsnapshots", "/").Output()
	if err != nil {
		return TMSnapshots{Names: []string{}, Note: "tmutil failed: " + err.Error()}
	}
	r := TMSnapshots{Available: true, Names: []string{}}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "com.apple.") {
			r.Names = append(r.Names, line)
		}
	}
	r.Count = len(r.Names)
	return r
}

func knownLocations() []locSpec {
	home, _ := os.UserHomeDir()
	specs := []locSpec{
		{"tmp", "/private/tmp"},
	}
	// $TMPDIR is /var/folders/xx/yyyy/T/; its parent holds this user's
	// temp (T), cache (C) and other (0) dirs.
	if t := os.Getenv("TMPDIR"); t != "" {
		if r, err := filepath.EvalSymlinks(t); err == nil {
			t = r
		}
		specs = append(specs, locSpec{"var-folders (current user)", filepath.Dir(filepath.Clean(t))})
	}
	specs = append(specs,
		locSpec{"user caches", filepath.Join(home, "Library/Caches")},
		locSpec{"Xcode DerivedData", filepath.Join(home, "Library/Developer/Xcode/DerivedData")},
		locSpec{"iOS simulators", filepath.Join(home, "Library/Developer/CoreSimulator")},
		locSpec{"trash", filepath.Join(home, ".Trash")},
		locSpec{"downloads", filepath.Join(home, "Downloads")},
	)
	return specs
}

func CheckFDA() FDAStatus {
	home, _ := os.UserHomeDir()
	s := FDAStatus{Denied: []string{}, Checked: []string{}}
	for _, rel := range []string{"Library/Mail", "Library/Safari", "Library/Messages", "Library/Containers/com.apple.stocks"} {
		p := filepath.Join(home, rel)
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		s.Checked = append(s.Checked, p)
		f, err := os.Open(p)
		if err == nil {
			_, err = f.Readdirnames(1)
			f.Close()
		}
		if err != nil && (errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.EPERM)) {
			s.Denied = append(s.Denied, p)
		}
	}
	s.LikelyMissing = len(s.Denied) > 0
	return s
}
