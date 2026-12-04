package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/scan"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "sub", "venik.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func dirNode(path string, size int64, kids ...*scan.Node) *scan.Node {
	if kids == nil {
		kids = []*scan.Node{}
	}
	return &scan.Node{Path: path, Name: filepath.Base(path), Kind: scan.KindDir, Size: size, Children: kids}
}

func result(root string, at time.Time, tree *scan.Node) *scan.Result {
	return &scan.Result{Root: root, SizeMode: "allocated", StartedAt: at, Tree: tree,
		Stats: scan.Stats{TotalSize: tree.Size, Files: 1, Dirs: 1}}
}

const mb = int64(1 << 20)

func TestSaveCompare(t *testing.T) {
	st := openTest(t)
	t0 := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	t1 := t0.Add(48 * time.Hour)
	a := dirNode("/r", 500*mb,
		dirNode("/r/grow", 100*mb), dirNode("/r/shrink", 300*mb), dirNode("/r/gone", 80*mb), dirNode("/r/tiny", 10*mb), dirNode("/r/same", 60*mb))
	b := dirNode("/r", 900*mb,
		dirNode("/r/grow", 400*mb), dirNode("/r/shrink", 100*mb), dirNode("/r/new", 200*mb), dirNode("/r/tiny", 12*mb), dirNode("/r/same", 60*mb))
	s1, err := st.Save(result("/r", t0, a), 100*mb, 50*mb, 1000*mb, 5000*mb)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := st.Save(result("/r", t1, b), 100*mb, 50*mb, 600*mb, 5000*mb)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Entries != 5 { // root + 4 entries >= 50M (tiny is below the save threshold)
		t.Errorf("entries = %d", s1.Entries)
	}
	g, err := st.Compare(s1, s2, 10*mb)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"/r": StatusGrew, "/r/grow": StatusGrew, "/r/shrink": StatusShrank, "/r/new": StatusNew, "/r/gone": StatusGone}
	if len(g.Changes) != len(want) {
		t.Fatalf("changes = %+v", g.Changes)
	}
	for _, c := range g.Changes {
		if want[c.Path] != c.Status {
			t.Errorf("%s: status %s, want %s", c.Path, c.Status, want[c.Path])
		}
	}
	if g.Changes[0].Path != "/r" || g.Changes[0].Delta != 400*mb { // sorted by |delta|
		t.Errorf("first change = %+v", g.Changes[0])
	}
	if g.Days != 2 || g.FreeDelta != -400*mb {
		t.Errorf("days=%v free delta=%d", g.Days, g.FreeDelta)
	}
	for _, c := range g.Changes {
		if c.Path == "/r/grow" && (c.PerDay != 150*mb || c.Pct != 300) {
			t.Errorf("grow: %+v", c)
		}
	}
	if PerDay(100, 0.5) != 0 || PerDay(100, 2) != 50 {
		t.Error("PerDay")
	}

	if l, _ := st.Latest("/r"); l.ID != s2.ID {
		t.Errorf("latest = %d", l.ID)
	}
	if p, _ := st.Previous(s2); p == nil || p.ID != s1.ID {
		t.Errorf("previous = %v", p)
	}
	if p, _ := st.Previous(s1); p != nil {
		t.Errorf("previous of first = %v", p)
	}
	if _, err := st.Get(999); err == nil {
		t.Error("Get(999): want error")
	}
}

func TestCoveringAndAnnotate(t *testing.T) {
	st := openTest(t)
	now := time.Now().Truncate(time.Second)
	if _, err := st.Save(result("/r", now.Add(-time.Hour), dirNode("/r", 300*mb, dirNode("/r/a", 200*mb, dirNode("/r/a/x", 100*mb)))), 1, 50*mb, 0, 0); err != nil {
		t.Fatal(err)
	}
	app := result("/r/a", now, dirNode("/r/a", 1))
	app.SizeMode = "apparent"
	if _, err := st.Save(app, 1, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	c, err := st.Covering("/r/a/x", "allocated")
	if err != nil || c == nil || c.Root != "/r" {
		t.Fatalf("covering = %+v, %v", c, err)
	}
	if c, _ := st.Covering("/other", "allocated"); c != nil {
		t.Errorf("covering /other = %+v", c)
	}
	if c, _ := st.Covering("/r/a", "apparent"); c == nil || c.Root != "/r/a" {
		t.Errorf("covering apparent = %+v", c)
	}
	entries, _ := st.Entries(1)
	tree := dirNode("/r/a", 260*mb, dirNode("/r/a/x", 100*mb), dirNode("/r/a/fresh", 60*mb), dirNode("/r/a/small", 10*mb))
	snap, _ := st.Get(1)
	Annotate(tree, snap, entries)
	if tree.Delta == nil || *tree.Delta != 60*mb || *tree.PrevSize != 200*mb {
		t.Errorf("root delta = %v", tree.Delta)
	}
	x, fresh, small := tree.Children[0], tree.Children[1], tree.Children[2]
	if x.Delta == nil || *x.Delta != 0 || x.New {
		t.Errorf("x = %+v", x)
	}
	if !fresh.New || fresh.Delta != nil {
		t.Errorf("fresh = %+v", fresh)
	}
	if small.New || small.Delta != nil { // below the save threshold: unknown
		t.Errorf("small = %+v", small)
	}
}

func TestPrunePolicy(t *testing.T) {
	st := openTest(t)
	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	var ids []int64
	// one snapshot per day for 60 days, newest first in ids
	for i := 0; i < 60; i++ {
		sn, err := st.Save(result("/r", now.Add(-time.Duration(i)*day), dirNode("/r", 1)), 1, 1, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sn.ID)
	}
	if _, err := st.Save(result("/other", now.Add(-100*day), dirNode("/other", 1)), 1, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	del, err := st.PlanPrune(DefaultPrunePolicy, now)
	if err != nil {
		t.Fatal(err)
	}
	// days 0..30 kept; days 31..59 thinned to one per ISO week; /other (only one) kept
	weeks := map[[2]int]bool{}
	for i := 31; i < 60; i++ {
		y, w := now.Add(-time.Duration(i) * day).ISOWeek()
		weeks[[2]int{y, w}] = true
	}
	if want := 29 - len(weeks); len(del) != want {
		t.Errorf("default policy deletes %d, want %d", len(del), want)
	}
	for _, d := range del {
		if now.Sub(d.CreatedAt) <= 30*day || d.Root != "/r" {
			t.Errorf("deleted recent or other root: %+v", d)
		}
	}
	keep, _ := st.PlanPrune(PrunePolicy{Keep: 10}, now)
	if len(keep) != 50 {
		t.Errorf("keep 10: deletes %d, want 50", len(keep))
	}
	older, _ := st.PlanPrune(PrunePolicy{OlderThan: 45 * day}, now)
	if len(older) != 15 { // days 46..59 of /r + /other
		t.Errorf("older than 45d: deletes %d, want 15", len(older))
	}
	if err := st.Delete([]int64{ids[0], ids[1]}); err != nil {
		t.Fatal(err)
	}
	list, _ := st.List("/r", time.Time{})
	if len(list) != 58 {
		t.Errorf("after delete: %d", len(list))
	}
	if e, _ := st.Entries(ids[0]); len(e) != 0 {
		t.Error("entries of deleted snapshot remain")
	}
}
