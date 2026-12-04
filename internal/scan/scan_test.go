package scan

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func write(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func find(n *Node, name string) *Node {
	var out *Node
	n.Walk(func(x *Node) {
		if out == nil && x.Name == name {
			out = x
		}
	})
	return out
}

// testTree builds:
//
//	big1.bin 3000, small.txt 10, sub/{big2.bin 5000, hard.bin (link to big2), link -> outside},
//	deep/a/b/c/file 4000, excluded/x.bin 9999, noread/ (mode 000, one file)
func testTree(t *testing.T) (root, outside string, linkLen int) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "root")
	outside = filepath.Join(base, "outside")
	write(t, filepath.Join(outside, "huge.bin"), 50000)
	write(t, filepath.Join(root, "big1.bin"), 3000)
	write(t, filepath.Join(root, "small.txt"), 10)
	write(t, filepath.Join(root, "sub", "big2.bin"), 5000)
	if err := os.Link(filepath.Join(root, "sub", "big2.bin"), filepath.Join(root, "sub", "hard.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "sub", "link")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "deep", "a", "b", "c", "file"), 4000)
	write(t, filepath.Join(root, "excluded", "x.bin"), 9999)
	write(t, filepath.Join(root, "noread", "secret"), 100)
	if err := os.Chmod(filepath.Join(root, "noread"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "noread"), 0o755) })
	return root, outside, len(outside)
}

func run(t *testing.T, o Options) *Result {
	t.Helper()
	sc, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return sc.Run()
}

func TestScanTree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode-000 dirs")
	}
	root, _, linkLen := testTree(t)
	for _, noBulk := range []bool{false, true} {
		t.Run(map[bool]string{false: "bulk", true: "readdir"}[noBulk], func(t *testing.T) {
			res := run(t, Options{Root: root, Threshold: 1000, Apparent: true, Excludes: []string{"excluded"}, NoBulk: noBulk})
			s := res.Stats
			// files: big1, small, big2, link, deep file (hard.bin skipped, noread unreadable, excluded skipped)
			if s.Files != 5 {
				t.Errorf("files = %d, want 5", s.Files)
			}
			if s.HardlinksSkipped != 1 {
				t.Errorf("hardlinks_skipped = %d, want 1", s.HardlinksSkipped)
			}
			if s.Excluded != 1 || find(res.Tree, "excluded") != nil {
				t.Errorf("excluded = %d, node present: %v", s.Excluded, find(res.Tree, "excluded") != nil)
			}
			if s.Errors < 1 || !res.Tree.Partial || len(res.Errors) == 0 {
				t.Errorf("unreadable dir: errors=%d partial=%v", s.Errors, res.Tree.Partial)
			}
			if !strings.HasSuffix(res.Errors[0].Path, "noread") {
				t.Errorf("error path = %s", res.Errors[0].Path)
			}
			sub := find(res.Tree, "sub")
			if sub == nil {
				t.Fatal("sub not retained")
			}
			fileBytes := int64(5000 + linkLen) // symlink counted by its own size, not followed
			if noBulk {
				if sub.Size < fileBytes { // readdir path adds directory inode sizes
					t.Errorf("sub size = %d, want >= %d", sub.Size, fileBytes)
				}
			} else if sub.Size != fileBytes {
				t.Errorf("sub size = %d, want %d", sub.Size, fileBytes)
			}
			if n := find(res.Tree, "huge.bin"); n != nil {
				t.Error("symlink was followed")
			}
			if b := find(res.Tree, "big1.bin"); b == nil || b.Size != 3000 || b.Kind != KindFile {
				t.Errorf("big1 = %+v", b)
			}
			if d := find(res.Tree, "deep"); d == nil || d.Dirs != 3 || d.Files != 1 {
				t.Errorf("deep = %+v", d)
			}
			if res.Tree.Dirs != 6 || s.Dirs != 7 { // sub deep a b c noread (+ root in stats)
				t.Errorf("dirs = %d (stats %d), want 6 (7)", res.Tree.Dirs, s.Dirs)
			}
			if !noBulk && !s.ReclaimableKnown {
				t.Error("bulk path should know private sizes on APFS")
			}
			if noBulk && s.ReclaimableKnown {
				t.Error("readdir path cannot know private sizes")
			}
		})
	}
}

func TestPrune(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode-000 dirs")
	}
	root, _, linkLen := testTree(t)
	res := run(t, Options{Root: root, Threshold: 1000, Apparent: true, Excludes: []string{"excluded"}})

	p := res.Tree.Prune(4500, 0, 0)
	if len(p.Children) != 1 || p.Children[0].Name != "sub" {
		t.Fatalf("children = %v", names(p))
	}
	// folded: small.txt (scan time), noread (scan time), big1.bin, deep (prune time)
	if p.OtherSize != 10+3000+4000 || p.OtherCount != 3 || p.OtherDirs != 5 {
		t.Errorf("other = %d/%d files/%d dirs", p.OtherSize, p.OtherCount, p.OtherDirs)
	}
	if res.Tree.OtherSize != 10 { // Prune returns a copy
		t.Errorf("original tree modified: %d", res.Tree.OtherSize)
	}

	d := res.Tree.Prune(1000, 1, 0)
	sub := find(d, "sub")
	if len(sub.Children) != 0 || sub.OtherSize != int64(5000+linkLen) || sub.OtherCount != 2 {
		t.Errorf("depth 1: sub = %+v", sub)
	}
	if len(d.Children) != 3 {
		t.Errorf("depth 1: root children = %v", names(d))
	}

	top := res.Tree.Prune(1000, 0, 1)
	if len(top.Children) != 1 || top.Children[0].Name != "sub" {
		t.Errorf("top 1: %v", names(top))
	}
	if top.OtherSize != 10+3000+4000 {
		t.Errorf("top 1: other = %d", top.OtherSize)
	}
	// sorted by size descending
	all := res.Tree.Prune(0, 0, 0)
	for i := 1; i < len(all.Children); i++ {
		if all.Children[i-1].Size < all.Children[i].Size {
			t.Errorf("not sorted: %v", names(all))
		}
	}
}

func names(n *Node) []string {
	var out []string
	for _, c := range n.Children {
		out = append(out, c.Name)
	}
	return out
}

func TestExcludePatterns(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir()) // full-path patterns see the resolved root
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "a", "build", "cache", "f"), 2000)
	write(t, filepath.Join(root, "a", "keep", "f"), 2000)
	write(t, filepath.Join(root, "b", "x.iso"), 2000)
	write(t, filepath.Join(root, "b", "y.bin"), 2000)
	res := run(t, Options{Root: root, Threshold: 1, Apparent: true,
		Excludes: []string{"build/cache", "*.iso", filepath.Join(root, "a", "keep")}})
	if res.Stats.Excluded != 3 || res.Stats.Files != 1 || find(res.Tree, "y.bin") == nil {
		t.Errorf("excluded=%d files=%d", res.Stats.Excluded, res.Stats.Files)
	}
}

func TestNewestMtimeAndAgeFilter(t *testing.T) {
	root := t.TempDir()
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	recent := time.Now().Add(-time.Hour).Truncate(time.Second)
	write(t, filepath.Join(root, "old", "o1"), 5000)
	write(t, filepath.Join(root, "mixed", "stale", "o2"), 5000)
	write(t, filepath.Join(root, "mixed", "fresh"), 5000)
	write(t, filepath.Join(root, "new", "n1"), 5000)
	for _, p := range []string{"old/o1", "mixed/stale/o2", "mixed/stale", "old"} {
		if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"mixed/fresh", "mixed", "new/n1", "new"} {
		if err := os.Chtimes(filepath.Join(root, p), recent, recent); err != nil {
			t.Fatal(err)
		}
	}
	for _, noBulk := range []bool{false, true} {
		res := run(t, Options{Root: root, Threshold: 1000, NoBulk: noBulk})
		if got := find(res.Tree, "old").NewestMtime.Time(); !got.Equal(old) {
			t.Errorf("old newest = %v", got)
		}
		if got := find(res.Tree, "mixed").NewestMtime.Time(); !got.Equal(recent) {
			t.Errorf("mixed newest = %v", got)
		}
		if got := find(res.Tree, "o2").NewestMtime.Time(); !got.Equal(old) {
			t.Errorf("file newest = %v", got)
		}
		cut := time.Now().Add(-90 * 24 * time.Hour)
		p := res.Tree.PruneWith(PruneOptions{MinSize: 1000, OlderThan: cut})
		got := names(p)
		if len(got) != 2 || find(p, "new") != nil || find(p, "fresh") != nil || find(p, "stale") == nil {
			t.Errorf("older-than: %v", got)
		}
		a := res.Tree.PruneWith(PruneOptions{MinSize: 1000, Sort: SortAge})
		if a.Children[0].Name != "old" || a.Children[len(a.Children)-1].NewestMtime.Time().Before(old) {
			t.Errorf("sort age: %v", names(a))
		}
	}
}

func TestUnixTimeJSON(t *testing.T) {
	b, _ := json.Marshal(struct{ A, B UnixTime }{0, UnixTime(time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC).Unix())})
	if !strings.Contains(string(b), `"A":null`) || !strings.Contains(string(b), `"B":"2024-05-0`) {
		t.Errorf("json = %s", b)
	}
}

func TestClonePrivateSize(t *testing.T) {
	dir := t.TempDir()
	var sfs unix.Statfs_t
	if err := unix.Statfs(dir, &sfs); err != nil || !strings.HasPrefix(string(sfs.Fstypename[:4]), "apfs") {
		t.Skip("not APFS")
	}
	orig := filepath.Join(dir, "a", "orig.bin")
	write(t, orig, 4<<20)
	if err := os.MkdirAll(filepath.Join(dir, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Clonefile(orig, filepath.Join(dir, "b", "clone.bin"), 0); err != nil {
		t.Skipf("clonefile: %v", err)
	}
	res := run(t, Options{Root: dir, Threshold: 1})
	a, b := find(res.Tree, "a"), find(res.Tree, "b")
	if a.Size < 4<<20 || b.Size < 4<<20 {
		t.Fatalf("sizes a=%d b=%d", a.Size, b.Size)
	}
	if a.Reclaimable != 0 || b.Reclaimable != 0 || res.Stats.Reclaimable > 64<<10 || !res.Stats.ReclaimableKnown {
		t.Errorf("reclaimable a=%d b=%d total=%d known=%v", a.Reclaimable, b.Reclaimable, res.Stats.Reclaimable, res.Stats.ReclaimableKnown)
	}
	if err := os.Remove(orig); err != nil {
		t.Fatal(err)
	}
	res = run(t, Options{Root: dir, Threshold: 1})
	if b := find(res.Tree, "b"); b.Reclaimable != b.Size {
		t.Errorf("after deleting the original: reclaimable=%d size=%d", b.Reclaimable, b.Size)
	}
	// NoReclaim: not asked, unknown
	res = run(t, Options{Root: dir, Threshold: 1, NoReclaim: true})
	if res.Stats.ReclaimableKnown || res.Stats.Reclaimable < 4<<20 {
		t.Errorf("no-reclaim: %+v", res.Stats)
	}
	// readdir fallback: unknown, counted at full size
	res = run(t, Options{Root: dir, Threshold: 1, NoBulk: true})
	if res.Stats.ReclaimableKnown || res.Stats.Reclaimable < 4<<20 {
		t.Errorf("fallback: %+v", res.Stats)
	}
}

func TestWorktreeOf(t *testing.T) {
	cases := []struct{ dir, content, want string }{
		{"/w", "gitdir: /r/.git/worktrees/w\n", "/r"},
		{"/x/w", "gitdir: ../r/.git/worktrees/w", "/x/r"},
		{"/w", "gitdir: /srv/repo.git/worktrees/w", "/srv/repo.git"},
		{"/r/sub", "gitdir: ../.git/modules/sub", ""},
		{"/w", "garbage", ""},
	}
	for _, c := range cases {
		if got := WorktreeOf(c.dir, c.content); got != c.want {
			t.Errorf("WorktreeOf(%q, %q) = %q, want %q", c.dir, c.content, got, c.want)
		}
	}
}

func TestScanTagsWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	repo := filepath.Join(base, "repo")
	gitRun(t, base, "init", "-q", "-b", "main", repo)
	gitRun(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init")
	gitRun(t, repo, "worktree", "add", "-q", filepath.Join(base, "wt"), "-b", "feature")
	write(t, filepath.Join(base, "wt", "big"), 5000)
	res := run(t, Options{Root: base, Threshold: 1000, FindRepos: true, Excludes: []string{".git"}})
	wt := find(res.Tree, "wt")
	if wt == nil || wt.Category != CatWorktree || wt.WorktreeOf != repo {
		t.Fatalf("wt = %+v", wt)
	}
	if len(res.GitRepos) != 1 || res.GitRepos[0] != repo {
		t.Errorf("repos = %v", res.GitRepos)
	}
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestCategorize(t *testing.T) {
	cases := []struct {
		name, path string
		dir        bool
		want       string
	}{
		{"node_modules", "/p/node_modules", true, CatDependencies},
		{"Caches", "/u/Library/Caches", true, CatCache},
		{"tmp", "/private/tmp", true, CatTmp},
		{"T", "/private/var/folders/ab/cd/T", true, CatTmp},
		{"C", "/private/var/folders/ab/cd/C", true, CatCache},
		{"app.log", "/x/app.log", false, CatLogs},
		{"src", "/x/src", true, ""},
	}
	for _, c := range cases {
		if got := Categorize(c.name, c.path, c.dir); got != c.want {
			t.Errorf("Categorize(%s) = %q, want %q", c.path, got, c.want)
		}
	}
}
