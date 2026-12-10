package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

const dfJSON = `{"Active":"2","Reclaimable":"1.2GB (45%)","Size":"2.6GB","TotalCount":"10","Type":"Images"}
{"Active":"1","Reclaimable":"0B (0%)","Size":"12.3kB","TotalCount":"3","Type":"Containers"}
{"Active":"0","Reclaimable":"512MB (100%)","Size":"512MB","TotalCount":"1","Type":"Local Volumes"}
{"Active":"0","Reclaimable":"3.1GB","Size":"3.1GB","TotalCount":"42","Type":"Build Cache"}
`

func TestParseDF(t *testing.T) {
	rows, err := ParseDF([]byte(dfJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %d", len(rows))
	}
	img := rows[0]
	if img.Type != "Images" || img.TotalCount != 10 || img.Active != 2 || img.Size != 2.6e9 || img.Reclaimable != 1.2e9 || img.ReclaimText != "1.2GB (45%)" {
		t.Errorf("images = %+v", img)
	}
	if rows[1].Size != 12300 || rows[1].Reclaimable != 0 || rows[3].Reclaimable != 3.1e9 {
		t.Errorf("rows = %+v", rows)
	}
	if _, err := ParseDF([]byte("{not json")); err == nil {
		t.Error("want error")
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"0B": 0, "1.5kB": 1500, "2MB": 2e6, "1GB": 1e9, "1TB": 1e12, "17": 17} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "GB", "1XB"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q): want error", bad)
		}
	}
}

func TestGetStatus(t *testing.T) {
	home := t.TempDir()
	raw := filepath.Join(home, "Library/Containers/com.docker.docker/Data/vms/0/data/Docker.raw")
	if err := os.MkdirAll(filepath.Dir(raw), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1 << 30); err != nil { // sparse: 1 GiB apparent, ~0 allocated
		t.Fatal(err)
	}
	f.Close()

	ok := func(ctx context.Context, name string, args ...string) ([]byte, error) { return []byte(dfJSON), nil }
	s := GetStatus(context.Background(), ok, home)
	if !s.DaemonRunning || len(s.SystemDF) != 4 {
		t.Errorf("running: %+v", s)
	}
	if runtime.GOOS == "darwin" {
		if len(s.DiskImages) != 1 || s.Note == "" {
			t.Fatalf("missing macOS disk image: %+v", s)
		}
		if img := s.DiskImages[0]; img.Apparent != 1<<30 || img.Allocated >= img.Apparent {
			t.Errorf("disk image = %+v", img)
		}
	} else if len(s.DiskImages) != 0 || s.Note != "" {
		t.Errorf("macOS disk image reported on Linux: %+v", s)
	}
	down := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("exit 1")
	}
	if s := GetStatus(context.Background(), down, home); s.DaemonRunning || !s.CLIInstalled || s.Error == "" {
		t.Errorf("daemon down: %+v", s)
	}
	missing := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("docker: %w", exec.ErrNotFound)
	}
	if s := GetStatus(context.Background(), missing, t.TempDir()); s.CLIInstalled || len(s.DiskImages) != 0 || s.Note != "" {
		t.Errorf("no docker: %+v", s)
	}
}
