// Package suggest produces rule-based cleanup suggestions. It never deletes
// or runs cleanup commands: every suggestion only describes what could be
// removed, why, and how (as text for the user).
//
// Rules are independent: declarative rules (data, evaluated by one generic
// engine, see DeclRule) and code rules for cases that need logic (package
// rules). A Registry holds both, with user rules from the config merged in.
package suggest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/idsulik/venik/internal/paths"
	"github.com/idsulik/venik/internal/scan"
)

// Safety levels.
const (
	Safe   = "safe"   // a cache or leftover the owner regenerates; deleting loses nothing important
	Review = "review" // probably unneeded, but look before deleting
	Risky  = "risky"  // may lose data or break something; only if you know what it is
)

// SafetyOrder is the display order of safety groups.
var SafetyOrder = []string{Safe, Review, Risky}

// ValidSafety reports whether s is a known safety level.
func ValidSafety(s string) bool { return s == Safe || s == Review || s == Risky }

// Suggestion is one cleanup candidate.
type Suggestion struct {
	ID    string   `json:"id"`   // unique: rule id, plus ":<suffix>" for per-item rules
	Rule  string   `json:"rule"` // id of the rule that produced it
	Title string   `json:"title"`
	Paths []string `json:"paths"`
	Size  int64    `json:"size"` // allocated bytes
	// Reclaimable is what deleting frees right away (APFS clones and
	// snapshots excluded); nil when unknown.
	Reclaimable *int64        `json:"reclaimable"`
	Safety      string        `json:"safety"`
	Why         string        `json:"why"`
	How         string        `json:"how"` // command or UI path, as text; never executed
	Evidence    []string      `json:"evidence"`
	NewestMtime scan.UnixTime `json:"newest_mtime"`
	Partial     bool          `json:"partial"` // some subpaths unreadable: size is a lower bound
	// Label is a short name telling items of one rule apart ("Profile 1",
	// a worktree dir name); empty means Title.
	Label string `json:"label,omitempty"`
	// Facts are short structured attributes shown as table columns
	// (e.g. branch, merged, dirty for worktrees), in display order.
	Facts []Fact `json:"facts,omitempty"`
	// Commands are exact shell commands that would perform the cleanup,
	// when the cleanup is a command at all; never executed by venik.
	Commands []string `json:"commands,omitempty"`
}

// Fact is one short key/value attribute of a suggestion.
type Fact struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Effective returns the reclaimable size if known, else the size.
func (s *Suggestion) Effective() int64 {
	if s.Reclaimable != nil {
		return *s.Reclaimable
	}
	return s.Size
}

// ApplyMeasure fills size-related fields from m.
func (s *Suggestion) ApplyMeasure(m Measure) {
	s.Size = m.Size
	s.Partial = m.Partial
	s.NewestMtime = scan.UnixTime(m.Newest.Unix())
	if m.Newest.IsZero() {
		s.NewestMtime = 0
	}
	if m.ReclaimKnown {
		r := m.Reclaimable
		s.Reclaimable = &r
	}
}

// AddMeasure accumulates m into s (for suggestions covering several paths).
func (s *Suggestion) AddMeasure(m Measure) {
	s.Size += m.Size
	s.Partial = s.Partial || m.Partial
	if t := scan.UnixTime(m.Newest.Unix()); !m.Newest.IsZero() && t > s.NewestMtime {
		s.NewestMtime = t
	}
	if m.ReclaimKnown {
		r := m.Reclaimable
		if s.Reclaimable != nil {
			r += *s.Reclaimable
		}
		s.Reclaimable = &r
	}
}

// Measure is the measured size of a path.
type Measure struct {
	Size         int64
	Reclaimable  int64
	ReclaimKnown bool
	Files        int64
	Newest       time.Time // newest mtime inside (zero if unknown)
	Partial      bool
}

// Runner runs external commands. Tests inject fakes.
type Runner interface {
	// Run executes name with args and returns stdout. A missing binary
	// returns an error wrapping exec.ErrNotFound.
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs real commands, each bounded by Timeout.
type ExecRunner struct{ Timeout time.Duration }

// Run implements Runner.
func (r ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, err
	}
	t := r.Timeout
	if t <= 0 {
		t = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return out, fmt.Errorf("%s: %w", name, ctx.Err())
	}
	return out, err
}

// Env is everything a rule may touch. Rules must use it instead of globals
// so they can be tested against a fake tree and fake commands.
type Env struct {
	GOOS    string // optional platform override for hermetic rule tests
	Home    string // home directory (absolute)
	Root    string // prefix for absolute paths ("" = real filesystem); tests use a temp dir
	Getenv  func(string) string
	Run     Runner
	Measure func(path string) (Measure, error)
	// LookPath reports whether a command is installed.
	LookPath func(name string) bool
	Now      func() time.Time
	MinSize  int64 // global --min-size
	// ProjectRoots are searched for project dependency dirs.
	ProjectRoots []string
	// DepsFresh / DepsOld are the project-age tiers for dependency dirs
	// (zero: 14d / 60d).
	DepsFresh, DepsOld time.Duration
	// SessionsOlder is the age of AI CLI transcripts to report (zero: 30d).
	SessionsOlder time.Duration
	// WorktreeRoots are scanned for linked git worktrees.
	WorktreeRoots []string
}

// Path maps a rule path to the filesystem: "~" expands to Home, $VAR and
// ${VAR} expand via Getenv, and other absolute paths get the Root prefix.
func (e *Env) Path(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(e.Home, p[1:])
	}
	if strings.HasPrefix(p, "$") {
		missing := false
		exp := os.Expand(p, func(k string) string {
			v := e.getenv(k)
			missing = missing || v == ""
			return v
		})
		if missing {
			return "" // an unset variable must not turn "$X/*" into "/*"
		}
		return filepath.Clean(exp) // env values are real paths already
	}
	if e.Root != "" && filepath.IsAbs(p) {
		return filepath.Join(e.Root, p)
	}
	return p
}

// OS returns the target platform (the host unless overridden in tests).
func (e *Env) OS() string {
	if e.GOOS != "" {
		return e.GOOS
	}
	return runtime.GOOS
}

func (e *Env) getenv(k string) string {
	get := e.Getenv
	if get == nil {
		get = func(string) string { return "" }
	}
	if e.OS() == "linux" {
		switch k {
		case "XDG_CONFIG_HOME":
			return paths.XDG(e.Home, get, k, ".config")
		case "XDG_CACHE_HOME":
			return paths.XDG(e.Home, get, k, ".cache")
		case "XDG_DATA_HOME":
			return paths.XDG(e.Home, get, k, ".local/share")
		}
	}
	return get(k)
}

// Exists reports whether path exists (without following a final symlink).
func (e *Env) Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// Output runs a command and returns its trimmed stdout, or "" on any error.
func (e *Env) Output(ctx context.Context, name string, args ...string) string {
	if e.Run == nil {
		return ""
	}
	out, err := e.Run.Run(ctx, name, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ScanMeasure measures a path with the scanner (allocated size, private
// size, newest mtime).
func ScanMeasure(path string) (Measure, error) {
	sc, err := scan.New(scan.Options{Root: path, Threshold: 1 << 62, Workers: 8})
	if err != nil {
		// A single file: scan.New only accepts directories.
		var st os.FileInfo
		if st, err = os.Lstat(path); err != nil {
			return Measure{}, err
		}
		return fileMeasure(path, st), nil
	}
	res := sc.Run()
	return Measure{
		Size: res.Stats.TotalSize, Reclaimable: res.Stats.Reclaimable, ReclaimKnown: res.Stats.ReclaimableKnown,
		Files: res.Stats.Files, Newest: newest(res.Tree.NewestMtime), Partial: res.Tree.Partial,
	}, nil
}

func newest(t scan.UnixTime) time.Time {
	if t <= 0 {
		return time.Time{}
	}
	return t.Time()
}

// Rule produces suggestions.
type Rule interface {
	ID() string
	// Check inspects the system through env. A rule whose tool or path is
	// missing returns no suggestions and no error.
	Check(ctx context.Context, env *Env) ([]Suggestion, error)
}

// Titled is implemented by rules with a human title.
type Titled interface{ Title() string }

// Rule kinds as shown by --list-rules.
const (
	KindBuiltin = "builtin" // declarative, embedded
	KindUser    = "user"    // declarative, from the config
	KindCode    = "code"
)

// Entry is a registered rule.
type Entry struct {
	Rule      Rule
	Kind      string
	Enabled   bool
	Overrides bool // a user rule that replaced a built-in rule of the same id
}

// Registry is an ordered set of rules keyed by id.
type Registry struct {
	entries []*Entry
	byID    map[string]*Entry
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byID: map[string]*Entry{}} }

// Add registers a rule. A rule with an existing id replaces it in place.
func (r *Registry) Add(rule Rule, kind string) {
	if e, ok := r.byID[rule.ID()]; ok {
		e.Rule, e.Overrides, e.Kind = rule, true, kind
		return
	}
	e := &Entry{Rule: rule, Kind: kind, Enabled: true}
	r.entries = append(r.entries, e)
	r.byID[rule.ID()] = e
}

// Disable turns off rules by id; unknown ids are an error.
func (r *Registry) Disable(ids []string) error {
	for _, id := range ids {
		e, ok := r.byID[id]
		if !ok {
			return fmt.Errorf("suggest.disable: unknown rule %q", id)
		}
		e.Enabled = false
	}
	return nil
}

// Only keeps just the given ids enabled (explicitly selected rules run even
// if disabled in the config); unknown ids are an error.
func (r *Registry) Only(ids []string) error {
	want := map[string]bool{}
	for _, id := range ids {
		if _, ok := r.byID[id]; !ok {
			return fmt.Errorf("unknown rule %q (see --list-rules)", id)
		}
		want[id] = true
	}
	for _, e := range r.entries {
		e.Enabled = want[e.Rule.ID()]
	}
	return nil
}

// Entries returns all rules in registration order.
func (r *Registry) Entries() []*Entry { return r.entries }

// RuleStatus is the outcome of one rule.
type RuleStatus struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Status      string `json:"status"` // ok | error | timeout
	Error       string `json:"error,omitempty"`
	Suggestions int    `json:"suggestions"`
	ElapsedMS   int64  `json:"elapsed_ms"`
}

// Report is the result of running a registry.
type Report struct {
	Suggestions      []Suggestion `json:"suggestions"`
	Rules            []RuleStatus `json:"rules"`
	TotalSize        int64        `json:"total_size"`
	TotalReclaimable int64        `json:"total_reclaimable"` // reclaimable where known, else size
	// RiskySize is the reclaimable (else full) size of risky suggestions,
	// which are not part of the totals above.
	RiskySize int64 `json:"risky_size"`
}

// RunOptions bound a run.
type RunOptions struct {
	Parallel    int           // concurrent rules (default 4)
	RuleTimeout time.Duration // per rule (default 2m); a timed-out rule is abandoned
}

// Run evaluates all enabled rules concurrently. Rule errors never abort the
// run; they are reported in Report.Rules.
func (r *Registry) Run(ctx context.Context, env *Env, o RunOptions) *Report {
	if o.Parallel <= 0 {
		o.Parallel = 4
	}
	if o.RuleTimeout <= 0 {
		o.RuleTimeout = 2 * time.Minute
	}
	var enabled []*Entry
	for _, e := range r.entries {
		if e.Enabled {
			enabled = append(enabled, e)
		}
	}
	type result struct {
		sugg   []Suggestion
		status RuleStatus
	}
	results := make([]result, len(enabled))
	sem := make(chan struct{}, o.Parallel)
	var wg sync.WaitGroup
	for i, e := range enabled {
		wg.Add(1)
		go func(i int, e *Entry) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			start := time.Now()
			st := RuleStatus{ID: e.Rule.ID(), Kind: e.Kind, Status: "ok"}
			rctx, cancel := context.WithTimeout(ctx, o.RuleTimeout)
			defer cancel()
			done := make(chan result, 1)
			go func() {
				s, err := e.Rule.Check(rctx, env)
				done <- result{sugg: s, status: RuleStatus{Error: errText(err)}}
			}()
			var res result
			select {
			case res = <-done:
				if res.status.Error != "" {
					st.Status, st.Error = "error", res.status.Error
				}
			case <-rctx.Done():
				st.Status, st.Error = "timeout", fmt.Sprintf("abandoned after %s", o.RuleTimeout)
			}
			for j := range res.sugg {
				if res.sugg[j].Rule == "" {
					res.sugg[j].Rule = st.ID
				}
				if res.sugg[j].ID == "" {
					res.sugg[j].ID = st.ID
				}
				if res.sugg[j].Evidence == nil {
					res.sugg[j].Evidence = []string{}
				}
			}
			st.Suggestions = len(res.sugg)
			st.ElapsedMS = time.Since(start).Milliseconds()
			results[i] = result{sugg: res.sugg, status: st}
		}(i, e)
	}
	wg.Wait()

	rep := &Report{Suggestions: []Suggestion{}, Rules: []RuleStatus{}}
	for _, res := range results {
		rep.Suggestions = append(rep.Suggestions, res.sugg...)
		rep.Rules = append(rep.Rules, res.status)
	}
	Sort(rep.Suggestions)
	rep.TotalSize, rep.TotalReclaimable = Totals(rep.Suggestions)
	for _, x := range rep.Suggestions {
		if x.Safety == Risky {
			rep.RiskySize += x.Effective()
		}
	}
	return rep
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "" // a missing tool is not an error: the rule just does not apply
	}
	return err.Error()
}

// Sort orders suggestions by safety group, then by reclaimable (or size)
// descending.
func Sort(s []Suggestion) {
	rank := map[string]int{Safe: 0, Review: 1, Risky: 2}
	sort.SliceStable(s, func(i, j int) bool {
		if rank[s[i].Safety] != rank[s[j].Safety] {
			return rank[s[i].Safety] < rank[s[j].Safety]
		}
		if a, b := s[i].Effective(), s[j].Effective(); a != b {
			return a > b
		}
		return s[i].ID < s[j].ID
	})
}

// Totals sums sizes of safe and review suggestions (risky ones are not
// "potential" savings), counting each path once: a suggestion path inside a
// path already counted (e.g. a user rule overlapping a built-in one) is
// skipped. Suggestions with several paths are counted in full.
func Totals(s []Suggestion) (size, reclaimable int64) {
	var counted []string
	inside := func(p string) bool {
		for _, c := range counted {
			if p == c || strings.HasPrefix(p, c+"/") {
				return true
			}
		}
		return false
	}
	for _, x := range s {
		if x.Safety == Risky {
			continue
		}
		dup := len(x.Paths) > 0
		for _, p := range x.Paths {
			if !inside(p) {
				dup = false
			}
		}
		if dup {
			continue
		}
		counted = append(counted, x.Paths...)
		size += x.Size
		reclaimable += x.Effective()
	}
	return size, reclaimable
}

// ShellQuote quotes a path for display in a shell command.
func ShellQuote(p string) string {
	if p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+@%:,=~", r))
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// Age formats a duration in days for evidence texts ("120d").
func Age(d time.Duration) string {
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
