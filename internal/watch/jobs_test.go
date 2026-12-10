package watch

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSystemd(t *testing.T) {
	j := Job{Label: WatchLabel, Args: []string{`/home/user/my bin/venik`, "watch", "check", `a"b\c%u${HOME}`},
		Env: map[string]string{"VENIK_DB": `/data/a%b$HOME.db`, "PATH": "/usr/bin"}, IntervalSec: 1800, RunAtLoad: true}
	service, timer := j.Systemd()
	for _, want := range []string{`ExecStart="/home/user/my bin/venik" "watch" "check" "a\"b\\c%%u$${HOME}"`,
		`Environment="VENIK_DB=/data/a%%b$HOME.db"`, "Type=oneshot", "IOSchedulingClass=idle"} {
		if !strings.Contains(service, want) {
			t.Errorf("service missing %q:\n%s", want, service)
		}
	}
	if strings.Index(service, "PATH=") > strings.Index(service, "VENIK_DB=") {
		t.Error("environment order is unstable")
	}
	for _, want := range []string{"OnUnitActiveSec=1800s", "OnStartupSec=10s", "WantedBy=timers.target"} {
		if !strings.Contains(timer, want) {
			t.Errorf("timer missing %q:\n%s", want, timer)
		}
	}
	_, daily := (Job{Label: SnapshotLabel, Hour: 3, Minute: 5}).Systemd()
	if !strings.Contains(daily, "OnCalendar=*-*-* 03:05:00\nPersistent=true") || strings.Contains(daily, "OnUnitActiveSec") {
		t.Errorf("daily timer:\n%s", daily)
	}
}

func TestJobFilesDoNotWrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "custom-config"))
	files, err := (Job{Label: WatchLabel, Args: []string{"/bin/true"}, IntervalSec: 60}).Files()
	if err != nil {
		t.Fatal(err)
	}
	want := 1
	if runtime.GOOS == "linux" {
		want = 2
	}
	if len(files) != want {
		t.Fatalf("files = %+v", files)
	}
	for _, file := range files {
		if _, err := os.Stat(file.Path); !os.IsNotExist(err) {
			t.Errorf("Files wrote %s", file.Path)
		}
		if runtime.GOOS == "linux" && !strings.Contains(file.Path, "custom-config/systemd/user/") {
			t.Errorf("wrong unit directory: %s", file.Path)
		}
	}
}
