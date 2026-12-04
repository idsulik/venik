package render

import (
	"strings"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/size"
)

func TestAge(t *testing.T) {
	day := 24 * time.Hour
	for d, want := range map[time.Duration]string{
		time.Minute: "<1h", 5 * time.Hour: "5h", 3 * day: "3d", 45 * day: "1mo", 250 * day: "8mo", 800 * day: "2y",
	} {
		if got := Age(d); got != want {
			t.Errorf("Age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestBarPct(t *testing.T) {
	if b := Bar(0.5, 4); b != "██  " {
		t.Errorf("Bar = %q", b)
	}
	if b := Bar(2, 2); b != "██" {
		t.Errorf("Bar clamp = %q", b)
	}
	if Pct(1, 4) != " 25.0%" || Pct(1, 0) != "     -" {
		t.Error("Pct")
	}
	if Plural(1, "file") != "1 file" || Plural(2, "dir") != "2 dirs" {
		t.Error("Plural")
	}
}

func TestTreeOutput(t *testing.T) {
	now := time.Now()
	gb := size.GiB
	d := 2 * gb
	old := scan.UnixTime(now.Add(-400 * 24 * time.Hour).Unix())
	tree := &scan.Node{Path: "/r", Name: "/r", Kind: scan.KindDir, Size: 10 * gb, Reclaimable: 10 * gb, Files: 3, Dirs: 2,
		NewestMtime: scan.UnixTime(now.Unix()), OtherSize: gb, OtherCount: 4, OtherDirs: 1, Children: []*scan.Node{
			{Path: "/r/clone", Name: "clone", Kind: scan.KindDir, Size: 6 * gb, Reclaimable: 0, NewestMtime: old, Delta: &d, Children: []*scan.Node{}},
			{Path: "/r/new.bin", Name: "new.bin", Kind: scan.KindFile, Size: 3 * gb, Reclaimable: 3 * gb, New: true, Category: "cache", Partial: true, Children: []*scan.Node{}},
		}}
	var b strings.Builder
	Tree(&b, Style{}, tree, TreeOptions{Now: now})
	out := b.String()
	for _, want := range []string{"clone/ ↑ +2.0 GiB ≈ 0 B reclaimable", "1y  ├── clone/", "new.bin [cache] (partial) new",
		"(other: 4 files, 1 dir, 1.0 GiB)", "(3 files, 2 dirs)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if ReclaimDiffers(100*size.MiB, 95*size.MiB) || !ReclaimDiffers(100*size.MiB, 50*size.MiB) || ReclaimDiffers(5*size.MiB, 0) {
		t.Error("ReclaimDiffers")
	}
	c := ComparedLine(&Compared{ID: 7, CreatedAt: now.Add(-72 * time.Hour), Root: "/r", SaveThreshold: 50 * size.MiB}, now)
	if !strings.HasPrefix(c, "compared with snapshot #7 (3d ago, root /r") {
		t.Errorf("compared line = %q", c)
	}
}
