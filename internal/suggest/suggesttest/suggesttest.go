// Package suggesttest provides fakes for testing suggest rules hermetically:
// a scripted command runner and an Env rooted in a temp dir.
package suggesttest

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/suggest"
)

// Resp is a scripted command result.
type Resp struct {
	Out string
	Err error
}

// Runner answers commands from a script keyed by "name arg1 arg2 ...";
// unknown commands fail with exec.ErrNotFound. Calls are recorded.
type Runner struct {
	mu     sync.Mutex
	Script map[string]Resp
	Calls  []string
}

// Run implements suggest.Runner.
func (r *Runner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := strings.Join(append([]string{name}, args...), " ")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Calls = append(r.Calls, key)
	resp, ok := r.Script[key]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, exec.ErrNotFound)
	}
	return []byte(resp.Out), resp.Err
}

// Env returns an Env whose Home is <tmp>/home and Root is <tmp>/root (so
// "/private/tmp/x" in a rule means <tmp>/root/private/tmp/x). Sizes are
// measured for real with the scanner; MinSize is 1 byte.
func Env(t *testing.T, r suggest.Runner) *suggest.Env {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	return &suggest.Env{
		Home:     home,
		GOOS:     "darwin", // legacy macOS fixtures run identically on every host
		Root:     filepath.Join(base, "root"),
		Getenv:   func(k string) string { return vars[k] },
		Run:      r,
		Measure:  suggest.ScanMeasure,
		LookPath: func(string) bool { return false },
		Now:      time.Now,
		MinSize:  1,
	}
}

// SetVar sets a variable seen through env.Getenv (Env must come from Env()).
func SetVar(env *suggest.Env, k, v string) {
	prev := env.Getenv
	env.Getenv = func(key string) string {
		if key == k {
			return v
		}
		return prev(key)
	}
}

// File writes n bytes at path (creating dirs) and optionally sets its mtime
// and the mtimes of its parent dirs up to stop.
func File(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Age sets the mtime of path and everything under it to time.Now()-d.
func Age(t *testing.T, path string, d time.Duration) {
	t.Helper()
	ts := time.Now().Add(-d)
	var paths []string
	_ = filepath.Walk(path, func(p string, _ os.FileInfo, err error) error {
		if err == nil {
			paths = append(paths, p)
		}
		return nil
	})
	for i := len(paths) - 1; i >= 0; i-- { // children before parents
		if err := os.Chtimes(paths[i], ts, ts); err != nil {
			t.Fatal(err)
		}
	}
}
