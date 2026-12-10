package watch

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/idsulik/venik/internal/paths"
)

type JobFile struct {
	Path, Content string
}

func UnitDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(paths.XDG(home, os.Getenv, "XDG_CONFIG_HOME", ".config"), "systemd", "user"), nil
}

// unitQuote escapes a systemd quoted string, including literal specifiers.
func unitQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s)
	return `"` + s + `"`
}

// Systemd renders a user oneshot service and its timer. ExecStart is argv,
// without a shell; dollar expansion is escaped separately from unit syntax.
func (j Job) Systemd() (service, timer string) {
	var b strings.Builder
	fmt.Fprintf(&b, "[Unit]\nDescription=venik %s\n\n[Service]\nType=oneshot\nNice=10\nIOSchedulingClass=idle\nExecStart=", j.Label)
	for i, arg := range j.Args {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(unitQuote(strings.ReplaceAll(arg, "$", "$$")))
	}
	b.WriteByte('\n')
	keys := make([]string, 0, len(j.Env))
	for k := range j.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "Environment=%s\n", unitQuote(k+"="+j.Env[k]))
	}
	service = b.String()
	b.Reset()
	fmt.Fprintf(&b, "[Unit]\nDescription=venik %s timer\n\n[Timer]\nUnit=%s.service\n", j.Label, j.Label)
	if j.IntervalSec > 0 {
		fmt.Fprintf(&b, "OnUnitActiveSec=%ds\n", j.IntervalSec)
		if j.RunAtLoad {
			b.WriteString("OnStartupSec=10s\n")
		}
	} else {
		fmt.Fprintf(&b, "OnCalendar=*-*-* %02d:%02d:00\nPersistent=true\n", j.Hour, j.Minute)
	}
	b.WriteString("\n[Install]\nWantedBy=timers.target\n")
	return service, b.String()
}

// Files returns the scheduler files without creating directories or loading jobs.
func (j Job) Files() ([]JobFile, error) {
	if runtime.GOOS == "linux" {
		d, err := UnitDir()
		if err != nil {
			return nil, err
		}
		service, timer := j.Systemd()
		return []JobFile{{filepath.Join(d, j.Label+".service"), service}, {filepath.Join(d, j.Label+".timer"), timer}}, nil
	}
	p, err := PlistPath(j.Label)
	if err != nil {
		return nil, err
	}
	return []JobFile{{p, j.Plist()}}, nil
}
