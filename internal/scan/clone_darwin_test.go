package scan

import (
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
