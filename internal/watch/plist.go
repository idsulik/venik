package watch

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Job labels.
const (
	WatchLabel    = "com.venik.watch"
	SnapshotLabel = "com.venik.snapshot"
)

// Job describes a launchd user agent.
type Job struct {
	Label   string
	Args    []string          // ProgramArguments; Args[0] must be an absolute path
	Env     map[string]string // EnvironmentVariables
	LogPath string            // stdout+stderr
	// Exactly one of these schedules is used.
	IntervalSec  int // StartInterval
	Hour, Minute int // StartCalendarInterval (when IntervalSec == 0)
	RunAtLoad    bool
}

// LaunchAgentsDir returns ~/Library/LaunchAgents.
func LaunchAgentsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents"), nil
}

// LogDir returns ~/Library/Logs/venik.
func LogDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Logs", "venik"), nil
}

// PlistPath returns where a job's plist lives.
func PlistPath(label string) (string, error) {
	d, err := LaunchAgentsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, label+".plist"), nil
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Plist renders the job as a launchd property list. Jobs run as background
// work: low CPU priority (Nice), low I/O priority and ProcessType=Background.
func (j Job) Plist() string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
`, esc(j.Label))
	for _, a := range j.Args {
		w("\t\t<string>%s</string>\n", esc(a))
	}
	w("\t</array>\n")
	if j.IntervalSec > 0 {
		w("\t<key>StartInterval</key>\n\t<integer>%d</integer>\n", j.IntervalSec)
	} else {
		w("\t<key>StartCalendarInterval</key>\n\t<dict>\n\t\t<key>Hour</key>\n\t\t<integer>%d</integer>\n\t\t<key>Minute</key>\n\t\t<integer>%d</integer>\n\t</dict>\n", j.Hour, j.Minute)
	}
	w("\t<key>RunAtLoad</key>\n\t<%t/>\n", j.RunAtLoad)
	w("\t<key>ProcessType</key>\n\t<string>Background</string>\n")
	w("\t<key>LowPriorityIO</key>\n\t<true/>\n")
	w("\t<key>Nice</key>\n\t<integer>10</integer>\n")
	if j.LogPath != "" {
		w("\t<key>StandardOutPath</key>\n\t<string>%s</string>\n", esc(j.LogPath))
		w("\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n", esc(j.LogPath))
	}
	if len(j.Env) > 0 {
		keys := make([]string, 0, len(j.Env))
		for k := range j.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		w("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		for _, k := range keys {
			w("\t\t<key>%s</key>\n\t\t<string>%s</string>\n", esc(k), esc(j.Env[k]))
		}
		w("\t</dict>\n")
	}
	w("</dict>\n</plist>\n")
	return b.String()
}
