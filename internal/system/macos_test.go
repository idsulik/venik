package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatfsVolumes(t *testing.T) {
	v, err := Statfs(t.TempDir())
	if err != nil || v.Total <= 0 || v.Free <= 0 || v.MountPoint == "" {
		t.Errorf("statfs = %+v, %v", v, err)
	}
	vols, err := Volumes()
	if err != nil {
		t.Fatal(err)
	}
	root := false
	for _, v := range vols {
		root = root || v.MountPoint == "/"
	}
	if !root {
		t.Errorf("volumes without /: %+v", vols)
	}
}

func TestMeasureDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), make([]byte, 10000), 0o644); err != nil {
		t.Fatal(err)
	}
	l := measureDir("x", dir)
	if !l.Exists || l.Files != 1 || l.Size < 10000 || l.Partial {
		t.Errorf("measure = %+v", l)
	}
	if l := measureDir("missing", filepath.Join(dir, "nope")); l.Exists || l.Note != "not found" {
		t.Errorf("missing = %+v", l)
	}
	if os.Geteuid() != 0 {
		locked := filepath.Join(dir, "locked")
		if err := os.Mkdir(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if l := measureDir("locked", locked); !l.Unreadable {
			t.Errorf("locked = %+v", l)
		}
	}
}
