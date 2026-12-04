package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.json")
	t.Setenv("VENIK_CONFIG", p)
	c, path, err := Load()
	if err != nil || path != p || c.MinSize != "" {
		t.Fatalf("missing file: %+v %s %v", c, path, err)
	}
	data := `{"min_size":"1G","depth":3,"watch":{"threshold":"10G"},
	  "suggest":{"rules":[{"id":"x"}],"disable":["trash"],"project_roots":["~/p"],"worktree_roots":["/w"]}}`
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	c, _, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.MinSize != "1G" || *c.Depth != 3 || c.Watch.Threshold != "10G" || len(c.Suggest.Rules) != 1 ||
		c.Suggest.Disable[0] != "trash" || c.Suggest.WorktreeRoots[0] != "/w" {
		t.Errorf("config = %+v", c)
	}
	if err := os.WriteFile(p, []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(); err == nil || !strings.Contains(err.Error(), "parse") {
		t.Errorf("bad json: %v", err)
	}
}

func TestExpandHomeOr(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for in, want := range map[string]string{"~": "/home/u", "~/x/y": "/home/u/x/y", "/abs": "/abs", "~other": "~other"} {
		if got := ExpandHome(in); got != want {
			t.Errorf("ExpandHome(%q) = %q, want %q", in, got, want)
		}
	}
	if Or("", "d") != "d" || Or("v", "d") != "v" {
		t.Error("Or")
	}
}
