package main

import (
	"strings"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/config"
	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/suggest"
)

func TestToAINode(t *testing.T) {
	now := time.Now()
	delta := int64(2 << 30)
	tree := &scan.Node{
		Path: "/x", Kind: scan.KindDir, Size: 10 << 30, Reclaimable: 10 << 30,
		NewestMtime: scan.UnixTime(now.Add(-48 * time.Hour).Unix()), OtherSize: 5 << 20, OtherCount: 7, OtherDirs: 2,
		Children: []*scan.Node{
			{Path: "/x/clone", Kind: scan.KindFile, Size: 4 << 30, Reclaimable: 1 << 20, New: true},
			{Path: "/x/grew", Kind: scan.KindDir, Size: 3 << 30, Reclaimable: 3 << 30, Delta: &delta, Category: "cache"},
		},
	}
	a := toAINode(tree, now)
	if a.Size != "10.0 GiB" || a.Reclaimable != "" || a.Unmodified == "" || !strings.Contains(a.Small, "7 files, 2 dirs") {
		t.Errorf("root: %+v", a)
	}
	if c := a.Children[0]; c.Growth != "new" || c.Reclaimable == "" {
		t.Errorf("clone: %+v", c)
	}
	if c := a.Children[1]; c.Growth != "+2.0 GiB" || c.Category != "cache" || c.Unmodified != "" {
		t.Errorf("grew: %+v", c)
	}
}

func TestToAISuggestions(t *testing.T) {
	r := int64(1 << 20)
	groups := []viewGroup{{Items: []viewItem{{N: 3, S: suggest.Suggestion{
		Title: "npm cache", Safety: suggest.Safe, Size: 2 << 30, Reclaimable: &r, Paths: []string{"/a"},
		Facts: []suggest.Fact{{Key: "branch", Value: "main"}}, Commands: []string{"npm cache clean --force"},
	}}}}}
	got := toAISuggestions(groups, time.Now())
	if len(got) != 1 || got[0].N != 3 || got[0].Reclaimable != "1.0 MiB" || got[0].Facts[0] != "branch: main" || len(got[0].Commands) != 1 {
		t.Errorf("%+v", got)
	}
}

func TestScanExplainFlags(t *testing.T) {
	old := cfg
	t.Cleanup(func() { cfg = old })
	cfg = &config.Config{Explain: config.Explain{Client: "codex"}}
	cases := []struct {
		args    []string
		err     string
		explain string
	}{
		{nil, "", ""},
		{[]string{"--explain"}, "", "codex"},
		{[]string{"--explain=claude"}, "", "claude"},
		{[]string{"--explain=codex", "--deep", "--model", "m"}, "", "codex"},
		{[]string{"--deep"}, "need --explain", ""},
		{[]string{"--model", "m"}, "need --explain", ""},
		{[]string{"--explain", "--json"}, "cannot be combined", ""},
	}
	for _, c := range cases {
		f := &scanFlags{}
		cmd := scanCmd(f)
		if err := cmd.ParseFlags(c.args); err != nil {
			t.Fatal(err)
		}
		o, err := resolveScanOpts(cmd, f)
		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%v: err %v, want %q", c.args, err, c.err)
			}
		case err != nil || o.explain != c.explain:
			t.Errorf("%v: %v %+v", c.args, err, o)
		}
	}
}
