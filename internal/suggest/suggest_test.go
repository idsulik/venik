package suggest_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/suggest"
	st "github.com/idsulik/venik/internal/suggest/suggesttest"
)

const day = 24 * time.Hour

func parseOne(t *testing.T, js string) *suggest.DeclRule {
	t.Helper()
	rules, err := suggest.ParseRules([]byte("[" + js + "]"))
	if err != nil {
		t.Fatal(err)
	}
	return rules[0]
}

func TestDeclarativeAggregate(t *testing.T) {
	env := st.Env(t, &st.Runner{})
	cache := filepath.Join(env.Home, ".cache", "tool")
	st.File(t, filepath.Join(cache, "a"), 3000)
	st.File(t, filepath.Join(cache, "sub", "b"), 2000)
	alt := filepath.Join(env.Home, "Library", "Caches", "tool")
	st.File(t, filepath.Join(alt, "c"), 1000)
	env.Run = &st.Runner{Script: map[string]st.Resp{"tool cache dir": {Out: cache + "\nnoise\n"}}}

	r := parseOne(t, `{"id":"tool-cache","title":"Tool cache","path_cmd":["tool","cache","dir"],
		"paths":["~/.cache/tool/sub","~/Library/Caches/tool"],"safety":"safe","why":"w","how":"tool clean {path}"}`)
	got, err := r.Check(context.Background(), env)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	s := got[0]
	if len(s.Paths) != 2 || s.Paths[0] != cache || s.Paths[1] != alt { // ~/.cache/tool/sub is nested: dropped
		t.Errorf("paths = %v", s.Paths)
	}
	if s.Size < 6000 || (runtime.GOOS == "darwin" && (s.Reclaimable == nil || *s.Reclaimable != s.Size)) || (runtime.GOOS == "linux" && s.Reclaimable != nil) {
		t.Errorf("size = %d reclaimable = %v", s.Size, s.Reclaimable)
	}
	if !strings.Contains(s.Evidence[0], "path from `tool cache dir`") || s.ID != "tool-cache" || s.Safety != suggest.Safe {
		t.Errorf("suggestion = %+v", s)
	}
	if !strings.HasPrefix(s.How, "tool clean "+cache+" "+alt) {
		t.Errorf("how = %q", s.How)
	}

	// min_size above the total: nothing
	big := parseOne(t, `{"id":"x","title":"t","paths":["~/.cache/tool"],"safety":"safe","how":"h","min_size":"1M"}`)
	if got, _ := big.Check(context.Background(), env); len(got) != 0 {
		t.Errorf("min_size: %+v", got)
	}
	// global --min-size also applies
	env.MinSize = 1 << 20
	if got, _ := r.Check(context.Background(), env); len(got) != 0 {
		t.Errorf("global min size: %+v", got)
	}
}

func TestDeclarativeEachMatchOlderThan(t *testing.T) {
	env := st.Env(t, &st.Runner{})
	tmp := filepath.Join(env.Root, "private", "tmp")
	// Allocated space includes directory blocks. Keep the cutoff well above
	// the space needed for a tiny file and its parent on Linux.
	const large = 256 << 10
	st.File(t, filepath.Join(tmp, "old run", "f"), large)
	st.File(t, filepath.Join(tmp, "fresh", "f"), large)
	st.File(t, filepath.Join(tmp, "old-small", "f"), 10)
	st.Age(t, filepath.Join(tmp, "old run"), 30*day)
	st.Age(t, filepath.Join(tmp, "old-small"), 30*day)
	userTmp := filepath.Join(env.Home, "T")
	st.File(t, filepath.Join(userTmp, "old run", "g"), large) // same base name: unique id
	st.Age(t, filepath.Join(userTmp, "old run"), 10*day)
	st.SetVar(env, "TMPDIR", userTmp+"/")

	r := parseOne(t, `{"id":"stale","title":"Stale","paths":["/private/tmp/*","$TMPDIR/*"],"older_than":"7d",
		"min_size":"128K","each_match":true,"safety":"review","why":"w","how":"rm -rf {path}"}`)
	got, err := r.Check(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d: %+v", len(got), got)
	}
	ids := map[string]suggest.Suggestion{}
	for _, s := range got {
		ids[s.ID] = s
	}
	a, ok1 := ids["stale:old run"]
	_, ok2 := ids["stale:old run~2"]
	if !ok1 || !ok2 {
		t.Fatalf("ids = %v", ids)
	}
	if a.How != "rm -rf '"+filepath.Join(tmp, "old run")+"'" {
		t.Errorf("how = %q", a.How)
	}
	if len(a.Evidence) != 1 || !strings.HasPrefix(a.Evidence[0], "not modified for 30d") {
		t.Errorf("evidence = %v", a.Evidence)
	}
	if a.NewestMtime == 0 || time.Since(a.NewestMtime.Time()) < 29*day {
		t.Errorf("newest = %v", a.NewestMtime)
	}
}

func TestValidate(t *testing.T) {
	cases := map[string]string{
		`{"title":"t","paths":["/a"],"safety":"safe","how":"h"}`:                            "id must match",
		`{"id":"Bad ID","title":"t","paths":["/a"],"safety":"safe","how":"h"}`:              "id must match",
		`{"id":"x","paths":["/a"],"safety":"safe","how":"h"}`:                               "title is required",
		`{"id":"x","title":"t","safety":"safe","how":"h"}`:                                  "paths or path_cmd",
		`{"id":"x","title":"t","paths":["/a"],"safety":"maybe","how":"h"}`:                  "safety must be",
		`{"id":"x","title":"t","paths":["/a"],"safety":"safe"}`:                             "how is required",
		`{"id":"x","title":"t","paths":["rel/a"],"safety":"safe","how":"h"}`:                "must be absolute",
		`{"id":"x","title":"t","paths":["/a/[b"],"safety":"safe","how":"h"}`:                "bad glob",
		`{"id":"x","title":"t","paths":["/a"],"safety":"safe","how":"h","older_than":"3x"}`: "bad older_than",
		`{"id":"x","title":"t","paths":["/a"],"safety":"safe","how":"h","min_size":"lots"}`: "bad min_size",
		`{"id":"x","title":"t","pathz":["/a"],"safety":"safe","how":"h"}`:                   "unknown field",
	}
	for js, want := range cases {
		_, err := suggest.ParseRules([]byte(`[{"id":"ok","title":"t","paths":["~/a"],"safety":"risky","how":"h"},` + js + `]`))
		if err == nil || !strings.Contains(err.Error(), want) || !strings.HasPrefix(err.Error(), "#2: ") {
			t.Errorf("%s: err = %v, want #2 ... %q", js, err, want)
		}
	}
	_, err := suggest.ParseRules([]byte(`[{"id":"a","title":"t","paths":["/a"],"safety":"safe","how":"h"},{"id":"a","title":"t","paths":["/b"],"safety":"safe","how":"h"}]`))
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := suggest.ParseRules([]byte(`{}`)); err == nil {
		t.Error("not an array: want error")
	}
}

func TestBuiltinRules(t *testing.T) {
	rules := suggest.BuiltinRules()
	if len(rules) < 20 {
		t.Errorf("only %d builtin rules", len(rules))
	}
	for _, r := range rules {
		if r.Title() == "" || r.ID() == "" {
			t.Errorf("rule %+v", r)
		}
	}
}

// fakeRule is a code rule with scripted behavior.
type fakeRule struct {
	id    string
	sugg  []suggest.Suggestion
	err   error
	sleep time.Duration
}

func (f fakeRule) ID() string { return f.id }
func (f fakeRule) Check(ctx context.Context, _ *suggest.Env) ([]suggest.Suggestion, error) {
	if f.sleep > 0 {
		select {
		case <-time.After(f.sleep):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.sugg, f.err
}

func ptr(n int64) *int64 { return &n }

func TestRegistry(t *testing.T) {
	reg := suggest.NewRegistry()
	builtin := parseOne(t, `{"id":"cache","title":"Built-in","paths":["/a"],"safety":"safe","how":"h"}`)
	reg.Add(builtin, suggest.KindBuiltin)
	reg.Add(fakeRule{id: "code"}, suggest.KindCode)
	user := parseOne(t, `{"id":"cache","title":"User","paths":["/b"],"safety":"review","how":"h"}`)
	reg.Add(user, suggest.KindUser)
	reg.Add(parseOne(t, `{"id":"mine","title":"Mine","paths":["/c"],"safety":"safe","how":"h"}`), suggest.KindUser)

	es := reg.Entries()
	if len(es) != 3 || es[0].Rule.(suggest.Titled).Title() != "User" || es[0].Kind != suggest.KindUser || !es[0].Overrides {
		t.Fatalf("override: %+v", es[0])
	}
	if err := reg.Disable([]string{"mine"}); err != nil || es[2].Enabled {
		t.Errorf("disable: %v %+v", err, es[2])
	}
	if err := reg.Disable([]string{"nope"}); err == nil || !strings.Contains(err.Error(), `unknown rule "nope"`) {
		t.Errorf("disable unknown: %v", err)
	}
	if err := reg.Only([]string{"mine"}); err != nil || !es[2].Enabled || es[0].Enabled || es[1].Enabled {
		t.Errorf("only: %v", err)
	}
	if err := reg.Only([]string{"zzz"}); err == nil {
		t.Error("only unknown: want error")
	}
}

func TestRun(t *testing.T) {
	reg := suggest.NewRegistry()
	reg.Add(fakeRule{id: "a", sugg: []suggest.Suggestion{
		{Title: "big review", Safety: suggest.Review, Size: 900, Paths: []string{"/x/big"}},
		{ID: "a:1", Title: "cache", Safety: suggest.Safe, Size: 500, Reclaimable: ptr(100), Paths: []string{"/x/c"}},
	}}, suggest.KindCode)
	reg.Add(fakeRule{id: "b", sugg: []suggest.Suggestion{
		{ID: "b:1", Title: "inner dup", Safety: suggest.Safe, Size: 50, Paths: []string{"/x/c/inner"}},
		{ID: "b:2", Title: "safe big", Safety: suggest.Safe, Size: 400, Paths: []string{"/y"}},
		{ID: "b:3", Title: "risky", Safety: suggest.Risky, Size: 10000, Paths: []string{"/z"}},
	}}, suggest.KindCode)
	reg.Add(fakeRule{id: "broken", err: errors.New("boom")}, suggest.KindCode)
	reg.Add(fakeRule{id: "no-tool", err: fmt.Errorf("x: %w", exec.ErrNotFound)}, suggest.KindCode)
	reg.Add(fakeRule{id: "slow", sleep: time.Minute}, suggest.KindCode)

	rep := reg.Run(context.Background(), &suggest.Env{}, suggest.RunOptions{RuleTimeout: 200 * time.Millisecond})
	var order []string
	for _, s := range rep.Suggestions {
		order = append(order, s.Title)
		if s.Evidence == nil || s.Rule == "" || s.ID == "" {
			t.Errorf("defaults not filled: %+v", s)
		}
	}
	want := "safe big,cache,inner dup,big review,risky" // by safety, then reclaimable/size
	if strings.Join(order, ",") != want {
		t.Errorf("order = %s, want %s", strings.Join(order, ","), want)
	}
	if rep.Suggestions[3].ID != "a" || rep.Suggestions[3].Rule != "a" {
		t.Errorf("default id: %+v", rep.Suggestions[3])
	}
	// inner dup is inside /x/c (counted), risky excluded
	if rep.TotalSize != 400+500+900 || rep.TotalReclaimable != 400+100+900 || rep.RiskySize != 10000 {
		t.Errorf("totals = %d/%d risky %d", rep.TotalSize, rep.TotalReclaimable, rep.RiskySize)
	}
	status := map[string]suggest.RuleStatus{}
	for _, r := range rep.Rules {
		status[r.ID] = r
	}
	if status["broken"].Status != "error" || status["broken"].Error != "boom" || status["no-tool"].Status != "ok" ||
		status["slow"].Status != "timeout" || status["a"].Suggestions != 2 {
		t.Errorf("statuses = %+v", status)
	}
}

func TestEnvPathAndQuote(t *testing.T) {
	env := &suggest.Env{Home: "/h", Root: "/fake", Getenv: func(k string) string {
		return map[string]string{"TMPDIR": "/var/t/"}[k]
	}}
	for in, want := range map[string]string{
		"~": "/h", "~/x": "/h/x", "/private/tmp/*": "/fake/private/tmp/*", "$TMPDIR/*": "/var/t/*", "${TMPDIR}/a": "/var/t/a", "$NOPE/x": "",
	} {
		if got := env.Path(in); got != want {
			t.Errorf("Path(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"/a/b-c.d": "/a/b-c.d", "/a b": "'/a b'", "it's": `'it'\''s'`, "": "''"} {
		if got := suggest.ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScanMeasureFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	st.File(t, p, 10000)
	m, err := suggest.ScanMeasure(p)
	if err != nil || m.Size < 10000 || m.Files != 1 || m.Newest.IsZero() {
		t.Errorf("file measure = %+v, %v", m, err)
	}
	m, err = suggest.ScanMeasure(dir)
	if err != nil || m.Size < 10000 || m.ReclaimKnown != (runtime.GOOS == "darwin") {
		t.Errorf("dir measure = %+v, %v", m, err)
	}
	if _, err := suggest.ScanMeasure(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing: want error")
	}
}

// Per-match IDs come from what the wildcard matched (the profile name),
// not from the shared base name of the matched path.
func TestDeclarativeEachMatchWildcardIDs(t *testing.T) {
	env := st.Env(t, &st.Runner{})
	chrome := filepath.Join(env.Home, "Library", "Application Support", "Google", "Chrome")
	st.File(t, filepath.Join(chrome, "Default", "Service Worker", "CacheStorage", "a"), 4000)
	st.File(t, filepath.Join(chrome, "Profile 1", "Service Worker", "CacheStorage", "a"), 3000)

	r := parseOne(t, `{"id":"chrome-site-storage","title":"t","each_match":true,
		"paths":["~/Library/Application Support/Google/Chrome/*/Service Worker/CacheStorage"],
		"safety":"safe","why":"w","how":"h"}`)
	got, err := r.Check(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, s := range got {
		ids[s.ID] = true
	}
	if len(got) != 2 || !ids["chrome-site-storage:Default"] || !ids["chrome-site-storage:Profile 1"] {
		t.Fatalf("ids = %v", ids)
	}
}

func TestBuiltinChromeRules(t *testing.T) {
	rules := suggest.BuiltinRules()
	want := map[string]bool{"chrome-on-device-model": false, "chrome-site-storage": false, "chrome-http-cache": false}
	for _, r := range rules {
		if _, ok := want[r.ID()]; ok {
			want[r.ID()] = true
		}
	}
	for id, found := range want {
		if !found {
			t.Errorf("builtin rule %s missing", id)
		}
	}
}
