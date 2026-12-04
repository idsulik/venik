// Package rules holds code rules: suggestions that need logic beyond the
// declarative engine (parsing tool output, matching installed software,
// walking projects). One rule per file.
package rules

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/idsulik/venik/internal/suggest"
)

// All returns every code rule.
func All() []suggest.Rule {
	return []suggest.Rule{
		SimRuntimes{},
		SimUnavailable{},
		BrewOrphans{},
		&AppLeftovers{},
		ProjectDeps{},
		Docker{},
		Android{},
		CodeSignClones{},
		Worktrees{},
		EditorState{},
		ClaudeDesktop{},
		AISessions{},
	}
}

// listDir returns the names in dir (sorted), or nil.
func listDir(dir string) []string {
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	names, _ := f.Readdirnames(-1)
	sort.Strings(names)
	return names
}

func isDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func daysAgo(now, t time.Time) string { return suggest.Age(now.Sub(t)) }

// measured builds a suggestion for one path with env.Measure; ok is false if
// the path cannot be measured or is below the global minimum size.
func measured(env *suggest.Env, s suggest.Suggestion, path string) (suggest.Suggestion, bool) {
	m, err := env.Measure(path)
	if err != nil || m.Size < env.MinSize || m.Size == 0 {
		return s, false
	}
	s.Paths = []string{path}
	s.ApplyMeasure(m)
	return s, true
}

func ctxDone(ctx context.Context) bool { return ctx.Err() != nil }

func base(p string) string { return filepath.Base(p) }
