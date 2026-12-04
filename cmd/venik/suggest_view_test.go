package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/suggest"
)

func ptr(v int64) *int64 { return &v }

func viewReport() *suggest.Report {
	wt := func(name, branch, dirty string, sz int64) suggest.Suggestion {
		return suggest.Suggestion{
			ID: "git-worktrees:/tmp/" + name, Rule: "git-worktrees", Title: "Git worktree " + name,
			Label: name, Safety: suggest.Risky, Size: sz, Reclaimable: ptr(sz), Paths: []string{"/tmp/" + name},
			Why: "may lose work", How: "git worktree remove /tmp/" + name,
			Commands: []string{"git -C /repo worktree remove /tmp/" + name},
			Facts:    []suggest.Fact{{Key: "repo", Value: "repo"}, {Key: "branch", Value: branch}, {Key: "dirty", Value: dirty}},
		}
	}
	return &suggest.Report{Suggestions: []suggest.Suggestion{
		{ID: "npm-cache", Rule: "npm-cache", Title: "npm cache", Safety: suggest.Safe, Size: 500, Reclaimable: ptr(500),
			Paths: []string{"/home/.npm"}, How: "npm cache clean --force", Commands: []string{"npm cache clean --force"}},
		{ID: "x:a", Rule: "x", Title: "X a", Label: "a", Safety: suggest.Safe, Size: 100, Reclaimable: ptr(100), Paths: []string{"/x/a"}, Why: "same"},
		{ID: "x:b", Rule: "x", Title: "X b", Label: "b", Safety: suggest.Safe, Size: 900, Reclaimable: ptr(900), Paths: []string{"/x/b"}, Why: "same"},
		{ID: "ui", Rule: "ui", Title: "UI only", Safety: suggest.Review, Size: 50, How: "Settings > Clear"},
		wt("small", "fix/a", "no", 10),
		wt("big", "feat/b", "3 files", 70),
	}}
}

func TestBuildViewGroupsAndNumbers(t *testing.T) {
	groups := buildView(viewReport(), map[string]string{"x": "X things", "git-worktrees": "Forgotten git worktrees"})
	var order []string
	for _, g := range groups {
		for _, it := range g.Items {
			order = append(order, it.S.ID)
		}
	}
	// safe: group x (1000) before npm (500), biggest item first; then review; then risky by size
	want := []string{"x:b", "x:a", "npm-cache", "ui", "git-worktrees:/tmp/big", "git-worktrees:/tmp/small"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v", order)
	}
	if groups[0].Title != "X things" || groups[0].Items[0].N != 1 || groups[3].Items[1].N != 6 {
		t.Errorf("groups = %+v", groups)
	}
}

func TestPrintSuggestionsCompact(t *testing.T) {
	rep := viewReport()
	groups := buildView(rep, map[string]string{"x": "X things", "git-worktrees": "Forgotten git worktrees"})
	var b bytes.Buffer
	printSuggestions(&b, render.Style{}, groups, rep, 1, 0, time.Now())
	out := b.String()
	for _, want := range []string{
		"X things", "#1", "  same", // group header and shared why once
		"repo: repo", // constant fact moved to the header
		"BRANCH", "DIRTY", "3 files",
		"(size only, reclaimable unknown)",
		"venik suggest show <#>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Count(out, "same") != 1 {
		t.Errorf("shared why printed more than once:\n%s", out)
	}
	if strings.Contains(out, "REPO") {
		t.Errorf("constant repo column not folded:\n%s", out)
	}
}

func TestPrintCommandsCommentsRisky(t *testing.T) {
	var b bytes.Buffer
	printCommands(&b, buildView(viewReport(), nil))
	out := b.String()
	if !strings.Contains(out, "\nnpm cache clean --force\n") {
		t.Errorf("safe command not runnable:\n%s", out)
	}
	if !strings.Contains(out, "# git -C /repo worktree remove /tmp/big") || strings.Contains(out, "\ngit -C /repo") {
		t.Errorf("risky command not commented out:\n%s", out)
	}
	if !strings.Contains(out, "#   (no command) Settings > Clear") {
		t.Errorf("how-only item missing:\n%s", out)
	}
}

func TestSelectItemsAndTrunc(t *testing.T) {
	ls := &lastSuggest{Items: buildView(viewReport(), nil)[0].Items}
	got, err := selectItems(ls, []string{"#2", "x:b"})
	if err != nil || len(got) != 2 || got[0].S.ID != "x:a" || got[1].S.ID != "x:b" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := selectItems(ls, []string{"42"}); err == nil {
		t.Error("unknown number accepted")
	}
	if s := truncMiddle("/very/long/path/to/something", 12); vlen(s) != 12 || !strings.Contains(s, "…") {
		t.Errorf("truncMiddle = %q", s)
	}
	if s := truncMiddle("short", 12); s != "short" {
		t.Errorf("truncMiddle = %q", s)
	}
}

func TestLastSuggestRoundTrip(t *testing.T) {
	t.Setenv("VENIK_DB", t.TempDir()+"/venik.db")
	rep := viewReport()
	rep.Suggestions[0].NewestMtime = 1700000000
	groups := buildView(rep, nil)
	if err := saveLastSuggest(groups, time.Now()); err != nil {
		t.Fatal(err)
	}
	ls, err := loadLastSuggest()
	if err != nil {
		t.Fatal(err)
	}
	if len(ls.Items) != 6 {
		t.Fatalf("items = %d", len(ls.Items))
	}
	for _, it := range ls.Items {
		if it.S.ID == "npm-cache" && it.S.NewestMtime != 1700000000 {
			t.Errorf("mtime = %d", it.S.NewestMtime)
		}
	}
}
