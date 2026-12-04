package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/config"
	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/store"
	"github.com/idsulik/venik/internal/suggest"
)

func TestParseHHMM(t *testing.T) {
	if h, m, err := parseHHMM("03:05"); err != nil || h != 3 || m != 5 {
		t.Errorf("03:05 = %d %d %v", h, m, err)
	}
	for _, bad := range []string{"3", "24:00", "12:60", "ab:cd", ""} {
		if _, _, err := parseHHMM(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestBuildRegistryWithUserRules(t *testing.T) {
	old := cfg
	t.Cleanup(func() { cfg = old })
	cfg = &config.Config{Suggest: config.Suggest{
		Rules: []json.RawMessage{
			json.RawMessage(`{"id":"stale-tmp","title":"Mine","paths":["/private/tmp/*"],"older_than":"3d","each_match":true,"safety":"review","how":"rm -rf {path}"}`),
			json.RawMessage(`{"id":"build-runs","title":"Build runs","paths":["/private/tmp/build-*"],"safety":"review","how":"Review completed builds before deleting."}`),
		},
		Disable: []string{"trash"},
	}}
	reg, err := buildRegistry()
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]*suggest.Entry{}
	for _, e := range reg.Entries() {
		kinds[e.Rule.ID()] = e
	}
	if e := kinds["stale-tmp"]; e.Kind != suggest.KindUser || !e.Overrides {
		t.Errorf("stale-tmp = %+v", e)
	}
	if e := kinds["build-runs"]; e == nil || e.Kind != suggest.KindUser || e.Overrides {
		t.Errorf("build-runs = %+v", e)
	}
	if kinds["trash"].Enabled || kinds["docker"].Kind != suggest.KindCode || kinds["npm-cache"].Kind != suggest.KindBuiltin {
		t.Error("disable/kinds wrong")
	}

	cfg = &config.Config{Suggest: config.Suggest{Rules: []json.RawMessage{json.RawMessage(`{"id":"x","title":"t","paths":["/a"],"safety":"nope","how":"h"}`)}}}
	if _, err := buildRegistry(); err == nil || !strings.Contains(err.Error(), "config suggest.rules: #1: rule x: safety") {
		t.Errorf("bad rule: %v", err)
	}
	cfg = &config.Config{Suggest: config.Suggest{Disable: []string{"nope"}}}
	if _, err := buildRegistry(); err == nil {
		t.Error("unknown disable: want error")
	}
}

func TestGrowthAlerts(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const gb = int64(1 << 30)
	node := func(p string, size int64, kids ...*scan.Node) *scan.Node {
		if kids == nil {
			kids = []*scan.Node{}
		}
		return &scan.Node{Path: p, Kind: scan.KindDir, Size: size, Children: kids}
	}
	save := func(at time.Time, tree *scan.Node) *store.Snapshot {
		sn, err := st.Save(&scan.Result{Root: "/r", SizeMode: "allocated", StartedAt: at, Tree: tree}, 1, 1, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return sn
	}
	t0 := time.Now().Add(-2 * time.Hour)
	a := save(t0, node("/r", 10*gb, node("/r/a", 5*gb, node("/r/a/x", 1*gb)), node("/r/b", 1*gb)))
	b := save(t0.Add(time.Hour), node("/r", 18*gb, node("/r/a", 12*gb, node("/r/a/x", 8*gb)), node("/r/b", 2*gb)))
	alerts, err := growthAlerts(st, a, b, 5*gb)
	if err != nil {
		t.Fatal(err)
	}
	// /r, /r/a and /r/a/x grew >= 5G (short interval counts as a day); only the innermost is kept
	if len(alerts) != 1 || alerts[0].Path != "/r/a/x" || alerts[0].PerDay != 7*gb {
		t.Errorf("alerts = %+v", alerts)
	}
}

func TestTopOffenders(t *testing.T) {
	tree := &scan.Node{Path: "/r", Kind: scan.KindDir, Size: 300, Children: []*scan.Node{
		{Path: "/r/a", Kind: scan.KindDir, Size: 200, Children: []*scan.Node{{Path: "/r/a/f", Kind: scan.KindFile, Size: 150, Children: []*scan.Node{}}}},
		{Path: "/r/b", Kind: scan.KindFile, Size: 90, Children: []*scan.Node{}},
	}}
	off := topOffenders(tree, 100, 5)
	if len(off) != 1 || off[0].Path != "/r/a/f" {
		t.Errorf("offenders = %+v", off)
	}
}
