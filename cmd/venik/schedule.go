package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/idsulik/venik/internal/config"
	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/store"
	"github.com/idsulik/venik/internal/suggest"
	"github.com/idsulik/venik/internal/watch"
	"github.com/spf13/cobra"
)

func newScheduleCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schedule",
		Short: "Scheduled snapshot scans and background jobs",
	}
	cmd.AddCommand(newScheduleRunCmd(), newInstallCmd(), newUninstallCmd())
	return cmd
}

// ---------------------------------------------------------------- run

type growAlert struct {
	Root    string  `json:"root"`
	Path    string  `json:"path"`
	Kind    string  `json:"kind"`
	Status  string  `json:"status"` // grew | new (see 'venik growth')
	OldSize int64   `json:"old_size"`
	NewSize int64   `json:"new_size"`
	Delta   int64   `json:"delta"`
	PerDay  int64   `json:"delta_per_day"` // normalized over max(interval, 1 day)
	Days    float64 `json:"days"`
	Action  string  `json:"action"` // notified | print-only | cooldown | notify-failed
}

type rootRun struct {
	Root       string `json:"root"`
	SnapshotID *int64 `json:"snapshot_id,omitempty"`
	PrevID     *int64 `json:"previous_snapshot_id,omitempty"`
	TotalSize  int64  `json:"total_size"`
	Files      int64  `json:"files"`
	Errors     int64  `json:"errors"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

type scheduleReport struct {
	SchemaVersion int               `json:"schema_version"`
	StartedAt     time.Time         `json:"started_at"`
	GrowAlert     int64             `json:"grow_alert_per_day"`
	Roots         []rootRun         `json:"roots"`
	Alerts        []growAlert       `json:"alerts"`
	Notification  *notification     `json:"notification,omitempty"`
	Pruned        []*store.Snapshot `json:"pruned"`
}

func newScheduleRunCmd() *cobra.Command {
	var (
		roots                                 []string
		growAlertStr, cooldownStr, minSizeStr string
		saveThrStr                            string
		noPrune, printOnly, jsonOut           bool
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Scan and save each configured root, alert on abnormal growth, prune old snapshots",
		Long: `For every root (--root, else "schedule.roots" from the config, else
platform defaults: home and temporary directories): run 'scan --save', compare with the
previous snapshot of that root and alert when a path grew faster than
--grow-alert per day (intervals shorter than a day count as one day). Alerts
are debounced per path with --cooldown. Afterwards the default retention
policy is applied (see 'venik snapshots prune') unless --no-prune.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			sc := cfg.Schedule
			if !cmd.Flags().Changed("root") {
				roots = sc.Roots
				if len(roots) == 0 {
					roots = config.DefaultRoots
				}
			}
			ga, err := parseSizeFlag("grow-alert", pick(cmd, "grow-alert", growAlertStr, sc.GrowAlert))
			if err != nil {
				return err
			}
			cooldown, err := parseDurFlag("cooldown", pick(cmd, "cooldown", cooldownStr, cfg.Watch.Cooldown))
			if err != nil {
				return err
			}
			o := &scanOpts{save: true, excludes: cfg.Excludes, noReclaim: true}
			if o.minSize, err = parseSizeFlag("min-size", pick(cmd, "min-size", minSizeStr, cfg.MinSize)); err != nil {
				return err
			}
			if o.saveThreshold, err = parseSizeFlag("save-threshold", pick(cmd, "save-threshold", saveThrStr, cfg.SaveThreshold)); err != nil {
				return err
			}
			rep, err := runSchedule(roots, o, ga, cooldown, !noPrune, printOnly)
			if err != nil {
				return err
			}
			if jsonOut {
				return render.JSON(os.Stdout, rep)
			}
			printSchedule(rep)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringArrayVar(&roots, "root", nil, "root to scan (repeatable); default from config or platform home/temp directories")
	fl.StringVar(&growAlertStr, "grow-alert", config.DefaultGrowAlert, "alert when a path grows faster than this per day")
	fl.StringVar(&cooldownStr, "cooldown", config.DefaultCooldown, "minimum time between alerts for the same path")
	fl.StringVar(&minSizeStr, "min-size", config.DefaultMinSize, "display threshold stored with the snapshot")
	fl.StringVar(&saveThrStr, "save-threshold", config.DefaultSaveThreshold, "store items at least this big")
	fl.BoolVar(&noPrune, "no-prune", false, "do not prune old snapshots afterwards")
	fl.BoolVar(&printOnly, "print-only", false, "print alerts instead of sending notifications; do not update state")
	fl.BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	return cmd
}

func runSchedule(roots []string, o *scanOpts, growPerDay int64, cooldown time.Duration, doPrune, printOnly bool) (*scheduleReport, error) {
	rep := &scheduleReport{SchemaVersion: 1, StartedAt: time.Now(), GrowAlert: growPerDay,
		Roots: []rootRun{}, Alerts: []growAlert{}, Pruned: []*store.Snapshot{}}
	st, err := openStore()
	if err != nil {
		return nil, err
	}
	defer st.Close()
	state, err := watch.LoadState(st.Path())
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var fresh []growAlert // alerts that are not in cooldown
	for _, root := range roots {
		root = config.ExpandHome(root)
		rr := rootRun{Root: root}
		res, snap, err := doScan(o, root)
		if err != nil {
			rr.Error = err.Error()
		}
		if res != nil {
			rr.Root, rr.TotalSize, rr.Files, rr.Errors, rr.DurationMS = res.Root, res.Stats.TotalSize, res.Stats.Files, res.Stats.Errors, res.Stats.DurationMS
		}
		if snap != nil {
			rr.SnapshotID = &snap.ID
			prev, err := st.Previous(snap)
			if err != nil {
				warnf("previous snapshot of %s: %v", root, err)
			}
			if prev != nil {
				rr.PrevID = &prev.ID
				alerts, err := growthAlerts(st, prev, snap, growPerDay)
				if err != nil {
					warnf("compare %s: %v", root, err)
				}
				for _, a := range alerts {
					if due, _ := state.Due("grow:"+a.Path, cooldown, now); !due {
						a.Action = "cooldown"
					} else {
						fresh = append(fresh, a)
						continue
					}
					rep.Alerts = append(rep.Alerts, a)
				}
			}
		}
		rep.Roots = append(rep.Roots, rr)
	}
	if len(fresh) > 0 {
		rep.Notification = growthNotification(fresh)
		action := deliver(rep.Notification, printOnly)
		for i := range fresh {
			fresh[i].Action = action
			if action == "notified" {
				state.Mark("grow:"+fresh[i].Path, now)
			}
		}
		if action == "notified" {
			if err := state.Save(); err != nil {
				warnf("save state: %v", err)
			}
		}
		rep.Alerts = append(rep.Alerts, fresh...)
	}
	if doPrune {
		if rep.Pruned, err = prune(st, store.DefaultPrunePolicy, false); err != nil {
			warnf("prune: %v", err)
		}
	}
	return rep, nil
}

// growthAlerts returns paths whose growth rate exceeds perDay. When both a
// directory and something inside it qualify, only the innermost is kept.
func growthAlerts(st *store.Store, prev, cur *store.Snapshot, perDay int64) ([]growAlert, error) {
	g, err := st.Compare(prev, cur, 1)
	if err != nil {
		return nil, err
	}
	days := g.Days
	norm := days
	if norm < 1 {
		norm = 1 // short intervals must reach the full daily amount
	}
	var hits []growAlert
	for _, c := range g.Changes {
		if c.Delta <= 0 {
			continue
		}
		rate := int64(float64(c.Delta) / norm)
		if rate >= perDay {
			hits = append(hits, growAlert{Root: cur.Root, Path: c.Path, Kind: c.Kind, Status: c.Status, OldSize: c.OldSize,
				NewSize: c.NewSize, Delta: c.Delta, PerDay: rate, Days: days})
		}
	}
	var out []growAlert
	for _, h := range hits {
		inner := false
		for _, o := range hits {
			if o.Path != h.Path && strings.HasPrefix(o.Path, h.Path+"/") {
				inner = true
				break
			}
		}
		if !inner {
			out = append(out, h)
		}
	}
	return out, nil
}

func growthNotification(alerts []growAlert) *notification {
	var parts []string
	for i, a := range alerts {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("+%d more", len(alerts)-3))
			break
		}
		parts = append(parts, fmt.Sprintf("%s %s/day", shortPath(a.Path), size.FormatSigned(a.PerDay)))
	}
	return &notification{Title: "venik: unusual disk growth", Message: strings.Join(parts, "; ")}
}

func printSchedule(r *scheduleReport) {
	for _, rr := range r.Roots {
		line := fmt.Sprintf("%-40s %10s  %d files  %.1fs", rr.Root, size.Format(rr.TotalSize), rr.Files, float64(rr.DurationMS)/1000)
		if rr.SnapshotID != nil {
			line += fmt.Sprintf("  snapshot #%d", *rr.SnapshotID)
		}
		if rr.PrevID != nil {
			line += fmt.Sprintf(" (prev #%d)", *rr.PrevID)
		}
		if rr.Errors > 0 {
			line += fmt.Sprintf("  %d unreadable", rr.Errors)
		}
		if rr.Error != "" {
			line += "  error: " + rr.Error
		}
		fmt.Println(line)
	}
	if len(r.Alerts) == 0 {
		fmt.Printf("No path grew faster than %s/day.\n", size.Format(r.GrowAlert))
	}
	for _, a := range r.Alerts {
		fmt.Printf("ALERT %-12s %s %s %s -> %s (%s/day)\n", a.Action, a.Path, a.Status, size.Format(a.OldSize), size.Format(a.NewSize), size.FormatSigned(a.PerDay))
	}
	if r.Notification != nil && len(r.Alerts) > 0 && r.Alerts[len(r.Alerts)-1].Action == "print-only" {
		fmt.Printf("Would notify: [%s] %s\n", r.Notification.Title, r.Notification.Message)
	}
	if len(r.Pruned) > 0 {
		fmt.Printf("Pruned %d old snapshot(s)\n", len(r.Pruned))
	}
}

// ---------------------------------------------------------------- install

type installFlags struct {
	interval, threshold, path, onLow, scanRoot, minSize, cooldown string
	at, growAlert, only                                           string
	roots                                                         []string
	dryRun                                                        bool
}

func newInstallCmd() *cobra.Command {
	f := &installFlags{}
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Write background jobs: free-space checks and daily snapshots",
		Long: `Generate launchd agents on macOS or systemd user services and timers on
Linux. Jobs check free space every --interval and save snapshots daily at --at.
Print the commands to activate the jobs; venik does not run them.
--dry-run prints the scheduler files and commands without writing anything.
Linux service output goes to the user journal (journalctl --user).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runInstall(cmd, f) },
	}
	fl := cmd.Flags()
	fl.StringVar(&f.interval, "interval", config.DefaultInterval, "free-space check interval")
	fl.StringVar(&f.threshold, "threshold", config.DefaultThreshold, "free-space alert threshold")
	fl.StringVar(&f.path, "path", "/", "volume to check")
	fl.StringVar(&f.onLow, "on-low", "notify", "action when low: notify|scan|both")
	fl.StringVar(&f.scanRoot, "scan-root", "~", "root scanned when --on-low includes scan")
	fl.StringVar(&f.minSize, "min-size", "", "min size passed to the jobs (default: config/100M)")
	fl.StringVar(&f.cooldown, "cooldown", config.DefaultCooldown, "minimum time between notifications")
	fl.StringVar(&f.at, "at", config.DefaultAt, "daily snapshot time, HH:MM (local)")
	fl.StringVar(&f.growAlert, "grow-alert", config.DefaultGrowAlert, "daily job: alert when a path grows faster than this per day")
	fl.StringArrayVar(&f.roots, "root", nil, "daily job roots (repeatable; default: config schedule.roots or platform home/temp directories)")
	fl.StringVar(&f.only, "only", "", "install only one job: watch|snapshot")
	fl.BoolVar(&f.dryRun, "dry-run", false, "print scheduler files and commands without writing anything")
	return cmd
}

func runInstall(cmd *cobra.Command, f *installFlags) error {
	if f.only != "" && f.only != "watch" && f.only != "snapshot" {
		return fmt.Errorf("--only must be watch or snapshot")
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	if strings.Contains(bin, "/go-build") {
		warnf("binary %s looks like a 'go run' temp file; install venik first (go install ./cmd/venik)", bin)
	}
	logDir, err := watch.LogDir()
	if err != nil {
		return err
	}
	env := map[string]string{"PATH": "/usr/bin:/bin:/usr/sbin:/sbin"}
	for _, k := range []string{"VENIK_DB", "VENIK_CONFIG", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	w := cfg.Watch
	for name, v := range map[string]string{
		"threshold":  pick(cmd, "threshold", f.threshold, w.Threshold),
		"grow-alert": pick(cmd, "grow-alert", f.growAlert, cfg.Schedule.GrowAlert),
		"min-size":   config.Or(f.minSize, "0"),
	} {
		if _, err := parseSizeFlag(name, v); err != nil {
			return err
		}
	}
	if _, err := parseDurFlag("cooldown", pick(cmd, "cooldown", f.cooldown, w.Cooldown)); err != nil {
		return err
	}
	if on := pick(cmd, "on-low", f.onLow, w.OnLow); on != "notify" && on != "scan" && on != "both" {
		return fmt.Errorf("--on-low must be notify, scan or both (got %q)", on)
	}
	var jobs []watch.Job

	if f.only != "snapshot" {
		ivStr := pick(cmd, "interval", f.interval, w.Interval)
		iv, err := parseDurFlag("interval", ivStr)
		if err != nil {
			return err
		}
		if iv < time.Minute {
			return fmt.Errorf("--interval must be at least 1m")
		}
		args := []string{bin, "watch", "check",
			"--threshold", pick(cmd, "threshold", f.threshold, w.Threshold),
			"--path", config.ExpandHome(pick(cmd, "path", f.path, w.Path)),
			"--on-low", pick(cmd, "on-low", f.onLow, w.OnLow),
			"--scan-root", config.ExpandHome(pick(cmd, "scan-root", f.scanRoot, w.ScanRoot)),
			"--cooldown", pick(cmd, "cooldown", f.cooldown, w.Cooldown)}
		if f.minSize != "" {
			args = append(args, "--min-size", f.minSize)
		}
		jobs = append(jobs, watch.Job{Label: watch.WatchLabel, Args: args, Env: env,
			LogPath: filepath.Join(logDir, "watch.log"), IntervalSec: int(iv.Seconds()), RunAtLoad: true})
	}
	if f.only != "watch" {
		hour, minute, err := parseHHMM(pick(cmd, "at", f.at, cfg.Schedule.At))
		if err != nil {
			return err
		}
		args := []string{bin, "schedule", "run",
			"--grow-alert", pick(cmd, "grow-alert", f.growAlert, cfg.Schedule.GrowAlert),
			"--cooldown", pick(cmd, "cooldown", f.cooldown, w.Cooldown)}
		for _, r := range f.roots { // without --root the job reads the config at run time
			args = append(args, "--root", config.ExpandHome(r))
		}
		if f.minSize != "" {
			args = append(args, "--min-size", f.minSize)
		}
		jobs = append(jobs, watch.Job{Label: watch.SnapshotLabel, Args: args, Env: env,
			LogPath: filepath.Join(logDir, "snapshot.log"), Hour: hour, Minute: minute})
	}

	for _, j := range jobs {
		files, err := j.Files()
		if err != nil {
			return err
		}
		for _, file := range files {
			if f.dryRun {
				fmt.Printf("# %s (dry run, not written)\n%s\n", file.Path, file.Content)
				continue
			}
			if err := os.MkdirAll(filepath.Dir(file.Path), 0o755); err != nil {
				return err
			}
			if runtime.GOOS == "darwin" {
				if err := os.MkdirAll(logDir, 0o755); err != nil {
					return err
				}
			}
			if err := os.WriteFile(file.Path, []byte(file.Content), 0o644); err != nil {
				return err
			}
			fmt.Printf("Wrote %s\n", file.Path)
		}
	}
	fmt.Println("After installing, activate with:")
	if runtime.GOOS == "linux" {
		fmt.Println("  systemctl --user daemon-reload")
		for _, j := range jobs {
			fmt.Printf("  systemctl --user enable --now %s.timer\n", j.Label)
		}
		fmt.Println("Logs: journalctl --user -u 'com.venik.*.service'")
	} else {
		uid := os.Getuid()
		for _, j := range jobs {
			p, _ := watch.PlistPath(j.Label)
			fmt.Printf("  launchctl bootout gui/%d/%s 2>/dev/null; launchctl bootstrap gui/%d %s\n", uid, j.Label, uid, suggest.ShellQuote(p))
		}
		fmt.Printf("Logs: %s\n", logDir)
		fmt.Println("Grant Full Disk Access to", bin, "(System Settings > Privacy & Security > Full Disk Access).")
	}
	return nil
}

func parseHHMM(s string) (int, int, error) {
	h, m, ok := strings.Cut(s, ":")
	hour, err1 := strconv.Atoi(h)
	minute, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("--at: want HH:MM, got %q", s)
	}
	return hour, minute, nil
}

func newUninstallCmd() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove background job files and print deactivation commands",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Println("First deactivate the jobs (venik only prints these commands):")
			for _, label := range []string{watch.WatchLabel, watch.SnapshotLabel} {
				if runtime.GOOS == "linux" {
					fmt.Printf("  systemctl --user disable --now %s.timer\n", label)
					fmt.Printf("  systemctl --user stop %s.service\n", label)
				} else {
					fmt.Printf("  launchctl bootout gui/%d/%s\n", os.Getuid(), label)
				}
			}
			for _, label := range []string{watch.WatchLabel, watch.SnapshotLabel} {
				files, err := (watch.Job{Label: label}).Files()
				if err != nil {
					return err
				}
				for _, file := range files {
					if _, err := os.Stat(file.Path); err != nil {
						if !errors.Is(err, fs.ErrNotExist) {
							return err
						}
						fmt.Printf("%s: not installed\n", file.Path)
						continue
					}
					if dryRun {
						fmt.Printf("Would remove %s\n", file.Path)
						continue
					}
					if err := os.Remove(file.Path); err != nil {
						return err
					}
					fmt.Printf("Removed %s\n", file.Path)
				}
			}
			if runtime.GOOS == "linux" {
				fmt.Println("After removing the files: systemctl --user daemon-reload")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only show what would be removed")
	return cmd
}
