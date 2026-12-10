// Package docker reads Docker disk usage: `docker system df` (when the
// daemon is reachable) and the Docker Desktop VM disk image on macOS.
package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// RunFunc runs a command and returns its stdout.
type RunFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// DFRow is one line of `docker system df`.
type DFRow struct {
	Type        string `json:"type"` // Images | Containers | Local Volumes | Build Cache
	TotalCount  int    `json:"total_count"`
	Active      int    `json:"active"`
	Size        int64  `json:"size"`        // bytes (parsed from Docker's decimal units)
	Reclaimable int64  `json:"reclaimable"` // bytes
	SizeText    string `json:"size_text"`   // as printed by Docker
	ReclaimText string `json:"reclaimable_text"`
}

// SystemDF runs `docker system df --format '{{json .}}'`. An error means the
// CLI is missing or the daemon is not reachable.
func SystemDF(ctx context.Context, run RunFunc) ([]DFRow, error) {
	out, err := run(ctx, "docker", "system", "df", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	return ParseDF(out)
}

// ParseDF parses JSON lines as printed by `docker system df --format '{{json .}}'`:
// {"Active":"2","Reclaimable":"1.2GB (45%)","Size":"2.6GB","TotalCount":"10","Type":"Images"}
func ParseDF(out []byte) ([]DFRow, error) {
	var rows []DFRow
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var raw struct {
			Type, Size, Reclaimable string
			TotalCount, Active      json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			return nil, fmt.Errorf("docker system df: %w", err)
		}
		r := DFRow{Type: raw.Type, SizeText: raw.Size, ReclaimText: raw.Reclaimable,
			TotalCount: atoiJSON(raw.TotalCount), Active: atoiJSON(raw.Active)}
		r.Size, _ = ParseSize(raw.Size)
		rec := raw.Reclaimable
		if i := strings.IndexByte(rec, '('); i >= 0 {
			rec = rec[:i]
		}
		r.Reclaimable, _ = ParseSize(rec)
		rows = append(rows, r)
	}
	return rows, sc.Err()
}

// atoiJSON accepts both "3" and 3.
func atoiJSON(b json.RawMessage) int {
	s := strings.Trim(string(b), `"`)
	n, _ := strconv.Atoi(s)
	return n
}

// ParseSize parses Docker's human sizes ("1.2GB", "512kB", "0B"): decimal
// units, as produced by go-units HumanSize.
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, func(r rune) bool { return !(r >= '0' && r <= '9' || r == '.') })
	num, unit := s, ""
	if i >= 0 {
		num, unit = s[:i], strings.TrimSpace(s[i:])
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0, fmt.Errorf("bad docker size %q", s)
	}
	mult := map[string]float64{"": 1, "B": 1, "kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12, "PB": 1e15}[unit]
	if mult == 0 {
		return 0, fmt.Errorf("bad docker size unit %q", s)
	}
	return int64(f * mult), nil
}

// RawImage is a Docker Desktop VM disk image (a sparse file).
type RawImage struct {
	Path      string `json:"path"`
	Allocated int64  `json:"allocated"` // what the disk actually loses
	Apparent  int64  `json:"apparent"`  // virtual disk limit
}

// RawImagePattern is where Docker Desktop keeps its VM disk image.
func RawImagePattern(home string) string {
	return filepath.Join(home, "Library/Containers/com.docker.docker/Data/vms/*/data/Docker.raw")
}

// RawImages finds Docker Desktop disk images under home.
func RawImages(home string) []RawImage {
	matches, _ := filepath.Glob(RawImagePattern(home))
	var out []RawImage
	for _, m := range matches {
		fi, err := os.Lstat(m)
		if err != nil {
			continue
		}
		r := RawImage{Path: m, Apparent: fi.Size(), Allocated: fi.Size()}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			r.Allocated = st.Blocks * 512
		}
		out = append(out, r)
	}
	return out
}

// RawNote explains why pruning may not shrink Docker.raw.
const RawNote = "Docker.raw is a sparse disk image: pruning frees space inside the VM, " +
	"but the file on the Mac may not shrink right away; to cap or reset it, lower the disk " +
	"size limit in Docker Desktop > Settings > Resources (this recreates the disk)."

// ExecRun runs a real command with a 10 s limit.
func ExecRun(ctx context.Context, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

// Status is Docker's disk usage as shown by `venik status`.
type Status struct {
	CLIInstalled  bool       `json:"cli_installed"`
	DaemonRunning bool       `json:"daemon_running"`
	Error         string     `json:"error,omitempty"` // why system df is unavailable
	SystemDF      []DFRow    `json:"system_df"`
	DiskImages    []RawImage `json:"disk_images"`
	Note          string     `json:"note,omitempty"`
}

// GetStatus probes the CLI and daemon (`docker system df`) and the Docker
// Desktop disk image under home.
func GetStatus(ctx context.Context, run RunFunc, home string) Status {
	s := Status{SystemDF: []DFRow{}}
	if runtime.GOOS == "darwin" {
		s.DiskImages = RawImages(home)
	}
	if s.DiskImages == nil {
		s.DiskImages = []RawImage{}
	}
	rows, err := SystemDF(ctx, run)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		s.Error = "docker CLI not installed"
	case err != nil:
		s.CLIInstalled = true
		s.Error = "daemon not running or not reachable"
	default:
		s.CLIInstalled, s.DaemonRunning, s.SystemDF = true, true, rows
	}
	if len(s.DiskImages) > 0 {
		s.Note = RawNote
	}
	return s
}
