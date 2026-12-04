package macos

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/idsulik/venik/internal/scan"
)

// TMSnapshots is the result of `tmutil listlocalsnapshots /`.
type TMSnapshots struct {
	Available bool     `json:"available"`
	Count     int      `json:"count"`
	Names     []string `json:"names"`
	Note      string   `json:"note,omitempty"`
}

// LocalSnapshots lists APFS local Time Machine snapshots. Their size is not
// reported by tmutil; they are freed automatically under disk pressure, or
// manually with `tmutil deletelocalsnapshots`.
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

// Location is the measured size of a well-known heavy place.
type Location struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	Size       int64  `json:"size"` // allocated bytes
	Files      int64  `json:"files"`
	Partial    bool   `json:"partial"`
	Unreadable bool   `json:"unreadable"` // some subpaths could not be read
	Errors     int64  `json:"errors"`
	Note       string `json:"note,omitempty"`
	ElapsedMS  int64  `json:"elapsed_ms"`
}

type locSpec struct{ name, path string }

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

// MeasureLocations sizes the well-known locations concurrently. Each check
// is best-effort: missing paths and permission errors become notes.
func MeasureLocations() []Location {
	specs := knownLocations()
	out := make([]Location, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(i int, sp locSpec) {
			defer wg.Done()
			out[i] = measureDir(sp.name, sp.path)
		}(i, sp)
	}
	wg.Wait()
	return out
}

func measureDir(name, path string) (l Location) {
	l = Location{Name: name, Path: path}
	start := time.Now()
	defer func() { l.ElapsedMS = time.Since(start).Milliseconds() }()
	if _, err := os.Lstat(path); err != nil {
		l.Note = noteFor(err)
		return l
	}
	l.Exists = true
	sc, err := scan.New(scan.Options{Root: path, Threshold: math.MaxInt64, Workers: 8, NoReclaim: true})
	if err != nil {
		l.Note = noteFor(err)
		return l
	}
	res := sc.Run()
	l.Size, l.Files, l.Partial, l.Errors = res.Stats.TotalSize, res.Stats.Files, res.Tree.Partial, res.Stats.Errors
	switch {
	case l.Partial && l.Files == 0 && res.Stats.Dirs <= 1:
		l.Unreadable = true
		l.Note = "unreadable: permission denied (grant Full Disk Access)"
	case l.Partial:
		l.Note = fmt.Sprintf("%d subpaths unreadable; size is a lower bound", l.Errors)
	}
	return l
}

func noteFor(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "not found"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, unix.EPERM):
		return "permission denied (Full Disk Access needed?)"
	default:
		return err.Error()
	}
}

// FDAStatus reports whether this process seems to lack Full Disk Access.
type FDAStatus struct {
	LikelyMissing bool     `json:"likely_missing"`
	Denied        []string `json:"denied"`  // protected dirs that returned EPERM
	Checked       []string `json:"checked"` // protected dirs that exist and were probed
}

// CheckFDA probes a few TCC-protected directories. Only a directory open +
// one entry read is attempted; nothing is read from files.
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
