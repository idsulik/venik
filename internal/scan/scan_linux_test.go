package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxSparseAndHardlinks(t *testing.T) {
	root := t.TempDir()
	if empty := run(t, Options{Root: root, Threshold: 1}); empty.Stats.ReclaimableKnown {
		t.Error("empty Linux directory must not claim private extent measurements")
	}
	p := filepath.Join(root, "sparse")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p, filepath.Join(root, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(root, "symlink")); err != nil {
		t.Fatal(err)
	}
	allocated := run(t, Options{Root: root, Threshold: 1})
	apparent := run(t, Options{Root: root, Threshold: 1, Apparent: true})
	if allocated.Stats.ReclaimableKnown || apparent.Stats.ReclaimableKnown {
		t.Error("private extent sizes are unknown on Linux")
	}
	if apparent.Stats.HardlinksSkipped != 1 || apparent.Stats.Files != 2 || apparent.Stats.Dirs != 1 {
		t.Errorf("link accounting = %+v", apparent.Stats)
	}
	if apparent.Stats.TotalSize < 64<<20 || allocated.Stats.TotalSize >= apparent.Stats.TotalSize {
		t.Errorf("allocated %d, apparent %d", allocated.Stats.TotalSize, apparent.Stats.TotalSize)
	}
}
