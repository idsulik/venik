package system

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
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
		l.Note = permissionNote()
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
		return permissionNote()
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
