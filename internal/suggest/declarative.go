package suggest

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/idsulik/venik/internal/size"
)

// DeclRule is a declarative rule: pure data evaluated by one generic engine.
// Built-in rules live in builtin_rules.json; users add more in the config
// ("suggest": {"rules": [...]}) with the same schema.
type DeclRule struct {
	Platforms []string            `json:"platforms,omitempty"`   // empty means every platform
	PathsByOS map[string][]string `json:"paths_by_os,omitempty"` // replaces paths on that OS
	RuleID    string              `json:"id"`
	RuleTitle string              `json:"title"`
	Paths     []string            `json:"paths,omitempty"` // globs; "~", $VAR expand
	// PathCmd is a command (argv, no shell) whose first stdout line is a
	// path, e.g. ["go", "env", "GOCACHE"]. Used in addition to Paths.
	PathCmd []string `json:"path_cmd,omitempty"`
	Safety  string   `json:"safety"`
	Why     string   `json:"why"`
	How     string   `json:"how"` // "{path}" is replaced by the (shell-quoted) path
	// Command is the exact cleanup command when there is one ("{path}" is
	// replaced like in How); shown by `suggest --commands`, never executed.
	Command   string `json:"command,omitempty"`
	OlderThan string `json:"older_than,omitempty"` // only entries not modified for this long
	MinSize   string `json:"min_size,omitempty"`   // ignore matches smaller than this
	EachMatch bool   `json:"each_match,omitempty"` // one suggestion per match instead of one in total

	olderThan time.Duration
	minSize   int64
}

//go:embed builtin_rules.json
var builtinJSON []byte

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ID implements Rule.
func (r *DeclRule) ID() string { return r.RuleID }

// Title implements Titled.
func (r *DeclRule) Title() string { return r.RuleTitle }

// Validate checks the rule and parses its durations and sizes.
func (r *DeclRule) Validate() error {
	fail := func(format string, a ...any) error {
		id := r.RuleID
		if id == "" {
			id = "(no id)"
		}
		return fmt.Errorf("rule %s: %s", id, fmt.Sprintf(format, a...))
	}
	switch {
	case !idRe.MatchString(r.RuleID):
		return fail("id must match %s", idRe)
	case r.RuleTitle == "":
		return fail("title is required")
	case len(r.Paths) == 0 && len(r.PathsByOS) == 0 && len(r.PathCmd) == 0:
		return fail("paths or path_cmd is required")
	case !ValidSafety(r.Safety):
		return fail("safety must be safe, review or risky (got %q)", r.Safety)
	case r.How == "":
		return fail("how is required")
	}
	allPaths := append([]string(nil), r.Paths...)
	for platform, ps := range r.PathsByOS {
		if platform != "linux" && platform != "darwin" {
			return fail("unsupported platform %q", platform)
		}
		allPaths = append(allPaths, ps...)
	}
	for _, platform := range r.Platforms {
		if platform != "linux" && platform != "darwin" {
			return fail("unsupported platform %q", platform)
		}
	}
	for _, p := range allPaths {
		if !(filepath.IsAbs(p) || p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "$")) {
			return fail("path %q must be absolute, start with ~/ or $VAR", p)
		}
		if _, err := filepath.Match(p, ""); err != nil {
			return fail("bad glob %q: %v", p, err)
		}
	}
	if r.OlderThan != "" {
		d, err := size.ParseDuration(r.OlderThan)
		if err != nil || d <= 0 {
			return fail("bad older_than %q (want e.g. 7d, 12h, 2w)", r.OlderThan)
		}
		r.olderThan = d
	}
	if r.MinSize != "" {
		n, err := size.Parse(r.MinSize)
		if err != nil {
			return fail("bad min_size %q: %v", r.MinSize, err)
		}
		r.minSize = n
	}
	return nil
}

// ParseRules decodes and validates a JSON array of declarative rules.
// Unknown fields are rejected so typos surface as errors.
func ParseRules(data []byte) ([]*DeclRule, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, err
	}
	rules := make([]*DeclRule, len(raws))
	seen := map[string]bool{}
	for i, raw := range raws {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		r := &DeclRule{}
		if err := dec.Decode(r); err != nil {
			return nil, fmt.Errorf("#%d: %w", i+1, err)
		}
		rules[i] = r
		if err := r.Validate(); err != nil {
			return nil, fmt.Errorf("#%d: %w", i+1, err)
		}
		if seen[r.RuleID] {
			return nil, fmt.Errorf("#%d: duplicate rule id %q", i+1, r.RuleID)
		}
		seen[r.RuleID] = true
	}
	return rules, nil
}

// BuiltinRules returns the embedded declarative rules.
func BuiltinRules() []*DeclRule {
	rules, err := ParseRules(builtinJSON)
	if err != nil {
		panic("builtin_rules.json: " + err.Error())
	}
	return rules
}

// Check implements Rule: resolve paths, measure, filter, build suggestions.
func (r *DeclRule) Check(ctx context.Context, env *Env) ([]Suggestion, error) {
	if len(r.Platforms) > 0 {
		supported := false
		for _, platform := range r.Platforms {
			supported = supported || platform == env.OS()
		}
		if !supported {
			return nil, nil
		}
	}
	paths := r.Paths
	if ps, ok := r.PathsByOS[env.OS()]; ok {
		paths = ps
	}
	type match struct {
		path, source string
		key          string // what the glob's wildcards matched, for per-match IDs
	}
	var matches []match
	seen := map[string]bool{}
	add := func(p, src, key string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		matches = append(matches, match{p, src, key})
	}
	if len(r.PathCmd) > 0 {
		if out := env.Output(ctx, r.PathCmd[0], r.PathCmd[1:]...); out != "" {
			p := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
			if filepath.IsAbs(p) && env.Exists(p) {
				add(filepath.Clean(p), "path from `"+strings.Join(r.PathCmd, " ")+"`", filepath.Base(p))
			}
		}
	}
	for _, pat := range paths {
		g := env.Path(pat)
		if g == "" {
			continue
		}
		found, _ := filepath.Glob(g)
		sort.Strings(found)
		for _, f := range found {
			add(f, "", wildcardKey(g, f))
		}
	}
	// Drop matches nested in other matches (e.g. path_cmd and a glob).
	var top []match
	for _, m := range matches {
		nested := false
		for _, o := range matches {
			if o.path != m.path && strings.HasPrefix(m.path, o.path+"/") {
				nested = true
			}
		}
		if !nested {
			top = append(top, m)
		}
	}

	minSize := max(r.minSize, env.MinSize)
	now := env.Now()
	var agg *Suggestion
	usedIDs := map[string]bool{}
	var out []Suggestion
	for _, m := range top {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		ms, err := env.Measure(m.path)
		if err != nil {
			continue
		}
		var ev []string
		if m.source != "" {
			ev = append(ev, m.source)
		}
		if r.olderThan > 0 {
			if ms.Newest.IsZero() || now.Sub(ms.Newest) < r.olderThan {
				continue
			}
			ev = append(ev, "not modified for "+Age(now.Sub(ms.Newest)))
		}
		if r.EachMatch {
			if ms.Size < minSize || ms.Size == 0 {
				continue
			}
			s := r.base()
			s.ID = r.RuleID + ":" + m.key
			for n := 2; usedIDs[s.ID]; n++ {
				s.ID = fmt.Sprintf("%s:%s~%d", r.RuleID, m.key, n)
			}
			usedIDs[s.ID] = true
			s.Paths = []string{m.path}
			s.Label = m.key
			s.How = strings.ReplaceAll(r.How, "{path}", ShellQuote(m.path))
			s.Commands = r.commands([]string{m.path})
			s.Evidence = ev
			s.ApplyMeasure(ms)
			out = append(out, s)
			continue
		}
		if agg == nil {
			s := r.base()
			agg = &s
			agg.Reclaimable = nil
		}
		agg.Paths = append(agg.Paths, m.path)
		agg.Evidence = append(agg.Evidence, ev...)
		agg.AddMeasure(ms)
	}
	if agg != nil && agg.Size >= minSize && agg.Size > 0 {
		path := agg.Paths[0]
		if len(agg.Paths) > 1 {
			path = strings.Join(quoteAll(agg.Paths), " ")
			agg.Evidence = dedup(agg.Evidence)
			if r.olderThan > 0 {
				agg.Evidence = append(agg.Evidence, fmt.Sprintf("%d entries not modified for %s+", len(agg.Paths), Age(r.olderThan)))
			}
		} else {
			path = ShellQuote(path)
		}
		agg.How = strings.ReplaceAll(r.How, "{path}", path)
		agg.Commands = r.commands(agg.Paths)
		out = append(out, *agg)
	}
	return out, nil
}

// commands expands Command for paths: one command per path when it refers
// to {path}, else the command once.
func (r *DeclRule) commands(paths []string) []string {
	if r.Command == "" {
		return nil
	}
	if !strings.Contains(r.Command, "{path}") {
		return []string{r.Command}
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = strings.ReplaceAll(r.Command, "{path}", ShellQuote(p))
	}
	return out
}

func (r *DeclRule) base() Suggestion {
	return Suggestion{Rule: r.RuleID, ID: r.RuleID, Title: r.RuleTitle, Safety: r.Safety, Why: r.Why, How: r.How}
}

func quoteAll(ps []string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = ShellQuote(p)
	}
	return out
}

func dedup(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// fileMeasure measures a single non-directory path.
func fileMeasure(path string, fi os.FileInfo) Measure {
	m := Measure{Files: 1, Newest: fi.ModTime(), Size: fi.Size()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		m.Size = st.Blocks * 512
	}
	return m
}

// wildcardKey returns the path components that the glob's wildcard components
// matched, joined by "/" (e.g. "Profile 1" for ".../Chrome/*/Service Worker"),
// so per-match suggestion IDs tell matches apart. Falls back to the base name.
func wildcardKey(glob, path string) string {
	gs := strings.Split(glob, "/")
	ps := strings.Split(path, "/")
	if len(gs) == len(ps) {
		var parts []string
		for i, g := range gs {
			if strings.ContainsAny(g, "*?[") {
				parts = append(parts, ps[i])
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "/")
		}
	}
	return filepath.Base(path)
}
