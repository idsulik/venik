package watch

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPlist(t *testing.T) {
	jobs := []Job{
		{Label: WatchLabel, Args: []string{"/usr/local/bin/venik", "watch", "check", "--threshold", "5G"},
			Env: map[string]string{"VENIK_DB": "/tmp/a&b.db", "PATH": "/usr/bin"}, LogPath: "/tmp/l.log", IntervalSec: 1800, RunAtLoad: true},
		{Label: SnapshotLabel, Args: []string{"/usr/local/bin/venik", "schedule", "run"}, Hour: 3, Minute: 5},
	}
	for _, j := range jobs {
		p := j.Plist()
		for _, want := range []string{"<string>" + j.Label + "</string>", "<key>ProcessType</key>", "<string>Background</string>",
			"<key>LowPriorityIO</key>", "<key>Nice</key>"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: missing %q", j.Label, want)
			}
		}
		if j.IntervalSec > 0 {
			if !strings.Contains(p, "<integer>1800</integer>") || !strings.Contains(p, "a&amp;b.db") || !strings.Contains(p, "<true/>") {
				t.Errorf("watch plist:\n%s", p)
			}
			if strings.Index(p, "PATH") > strings.Index(p, "VENIK_DB") {
				t.Error("env keys not sorted")
			}
		} else if !strings.Contains(p, "<key>Hour</key>\n\t\t<integer>3</integer>") || !strings.Contains(p, "<integer>5</integer>") {
			t.Errorf("snapshot plist:\n%s", p)
		}
		if _, err := exec.LookPath("plutil"); err == nil {
			f := filepath.Join(t.TempDir(), j.Label+".plist")
			if err := os.WriteFile(f, []byte(p), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("plutil", "-lint", f).CombinedOutput(); err != nil {
				t.Errorf("plutil -lint: %v\n%s", err, out)
			}
		}
	}
}

func TestState(t *testing.T) {
	db := filepath.Join(t.TempDir(), "venik.db")
	s, err := LoadState(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	if due, last := s.Due("k", time.Hour, now); !due || !last.IsZero() {
		t.Error("empty state must be due")
	}
	s.Mark("k", now)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s2, err := LoadState(db)
	if err != nil {
		t.Fatal(err)
	}
	if due, last := s2.Due("k", time.Hour, now.Add(30*time.Minute)); due || !last.Equal(now) {
		t.Errorf("within cooldown: due=%v last=%v", due, last)
	}
	if due, _ := s2.Due("k", time.Hour, now.Add(2*time.Hour)); !due {
		t.Error("after cooldown must be due")
	}
}

func TestPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := PlistPath(WatchLabel)
	if err != nil || !strings.HasSuffix(p, "Library/LaunchAgents/com.venik.watch.plist") {
		t.Errorf("PlistPath = %s, %v", p, err)
	}
	suffix := "Library/Logs/venik"
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_STATE_HOME", "")
		suffix = ".local/state/venik"
	}
	if d, err := LogDir(); err != nil || !strings.HasSuffix(d, suffix) {
		t.Errorf("LogDir = %s, %v", d, err)
	}
}
