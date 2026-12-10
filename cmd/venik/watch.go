package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/idsulik/venik/internal/config"
	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/store"
	"github.com/idsulik/venik/internal/system"
	"github.com/idsulik/venik/internal/watch"
)

func newWatchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Low free-space checks and background scheduling",
	}
	cmd.AddCommand(newWatchCheckCmd(), newInstallCmd(), newUninstallCmd())
	return cmd
}

// Offender is a big item reported in alerts.
type Offender struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Category string `json:"category,omitempty"`
}

// topOffenders returns the n biggest "leaf" items of the tree (retained
// nodes without retained children): the most specific culprits.
func topOffenders(tree *scan.Node, minSize int64, n int) []Offender {
	var out []Offender
	pruned := tree.Prune(minSize, 0, 0)
	pruned.Walk(func(x *scan.Node) {
		if len(x.Children) == 0 && x != pruned {
			out = append(out, Offender{Path: x.Path, Kind: x.Kind, Size: x.Size, Category: x.Category})
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	if len(out) > n {
		out = out[:n]
	}
	if out == nil {
		out = []Offender{}
	}
	return out
}

type notification struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

type checkResult struct {
	SchemaVersion int           `json:"schema_version"`
	CheckedAt     time.Time     `json:"checked_at"`
	Path          string        `json:"path"`
	MountPoint    string        `json:"mount_point"`
	Free          int64         `json:"free"`
	Total         int64         `json:"total"`
	Threshold     int64         `json:"threshold"`
	Low           bool          `json:"low"`
	Action        string        `json:"action"` // none | notified | print-only | scanned | cooldown | notify-failed
	LastNotified  *time.Time    `json:"last_notified,omitempty"`
	Notification  *notification `json:"notification,omitempty"`
	ScanRoot      string        `json:"scan_root,omitempty"`
	SnapshotID    *int64        `json:"snapshot_id,omitempty"`
	Offenders     []Offender    `json:"offenders"`
	Error         string        `json:"error,omitempty"`
}

type checkFlags struct {
	threshold, path, onLow, scanRoot, minSize, cooldown string
	printOnly, jsonOut                                  bool
}

func newWatchCheckCmd() *cobra.Command {
	f := &checkFlags{}
	cmd := &cobra.Command{
		Use:   "check",
		Short: "One-shot free-space check; notify (and optionally scan) when below --threshold",
		Long: `Check free space on the volume containing --path. If it is below --threshold:
  --on-low notify  send a desktop notification (default)
  --on-low scan    run 'scan --save' of --scan-root (no notification)
  --on-low both    scan, then notify with the top offenders
Notifications are debounced: at most one per --cooldown (state is kept in
watch-state.json next to the database). --print-only shows the notification
instead of sending it and does not update the debounce state.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runWatchCheck(cmd, f) },
	}
	fl := cmd.Flags()
	fl.StringVar(&f.threshold, "threshold", config.DefaultThreshold, "alert when free space is below this")
	fl.StringVar(&f.path, "path", "/", "a path on the volume to check")
	fl.StringVar(&f.onLow, "on-low", "notify", "action when low: notify|scan|both")
	fl.StringVar(&f.scanRoot, "scan-root", "~", "root to scan when --on-low includes scan")
	fl.StringVar(&f.minSize, "min-size", config.DefaultMinSize, "min size for offenders in the scan")
	fl.StringVar(&f.cooldown, "cooldown", config.DefaultCooldown, "minimum time between notifications")
	fl.BoolVar(&f.printOnly, "print-only", false, "print the notification instead of sending it; do not update state")
	fl.BoolVar(&f.jsonOut, "json", false, "print machine-readable JSON")
	return cmd
}

func runWatchCheck(cmd *cobra.Command, f *checkFlags) error {
	w := cfg.Watch
	threshold, err := parseSizeFlag("threshold", pick(cmd, "threshold", f.threshold, w.Threshold))
	if err != nil {
		return err
	}
	cooldown, err := parseDurFlag("cooldown", pick(cmd, "cooldown", f.cooldown, w.Cooldown))
	if err != nil {
		return err
	}
	minSize, err := parseSizeFlag("min-size", pick(cmd, "min-size", f.minSize, cfg.MinSize))
	if err != nil {
		return err
	}
	onLow := pick(cmd, "on-low", f.onLow, w.OnLow)
	if onLow != "notify" && onLow != "scan" && onLow != "both" {
		return fmt.Errorf("--on-low must be notify, scan or both (got %q)", onLow)
	}
	path := config.ExpandHome(pick(cmd, "path", f.path, w.Path))
	scanRoot := config.ExpandHome(pick(cmd, "scan-root", f.scanRoot, w.ScanRoot))

	vol, err := system.Statfs(path)
	if err != nil {
		return err
	}
	now := time.Now()
	r := &checkResult{SchemaVersion: 1, CheckedAt: now, Path: path, MountPoint: vol.MountPoint,
		Free: vol.Free, Total: vol.Total, Threshold: threshold, Low: vol.Free < threshold,
		Action: "none", Offenders: []Offender{}}

	if r.Low {
		dbPath, err := store.DefaultPath()
		if err != nil {
			return err
		}
		state, err := watch.LoadState(dbPath)
		if err != nil {
			return err
		}
		key := "low:" + vol.MountPoint
		due, last := state.Due(key, cooldown, now)
		if !last.IsZero() {
			r.LastNotified = &last
		}
		if !due {
			r.Action = "cooldown"
		} else {
			if onLow != "notify" {
				r.ScanRoot = scanRoot
				o := &scanOpts{minSize: minSize, saveThreshold: minSize, save: true, excludes: cfg.Excludes, noReclaim: true}
				if t, err := size.Parse(config.Or(cfg.SaveThreshold, config.DefaultSaveThreshold)); err == nil {
					o.saveThreshold = t
				}
				res, snap, err := doScan(o, scanRoot)
				if err != nil {
					r.Error = err.Error()
				}
				if res != nil {
					r.Offenders = topOffenders(res.Tree, minSize, 5)
				}
				if snap != nil {
					r.SnapshotID = &snap.ID
				}
			}
			if onLow == "scan" {
				r.Action = "scanned"
			} else {
				r.Notification = lowSpaceNotification(vol, threshold, r.Offenders)
				r.Action = deliver(r.Notification, f.printOnly)
			}
			// Debounce scans too, so a full disk is not rescanned every interval.
			if r.Action == "notified" || r.Action == "scanned" && !f.printOnly {
				state.Mark(key, now)
				if err := state.Save(); err != nil {
					warnf("save state: %v", err)
				}
			}
		}
	}
	if f.jsonOut {
		return render.JSON(os.Stdout, r)
	}
	printCheck(r)
	return nil
}

// deliver sends (or prints) a notification and returns the resulting action.
func deliver(n *notification, printOnly bool) string {
	if printOnly {
		return "print-only"
	}
	if err := watch.Notify(n.Title, n.Message); err != nil {
		warnf("notification failed: %v", err)
		return "notify-failed"
	}
	return "notified"
}

func lowSpaceNotification(vol system.Volume, threshold int64, off []Offender) *notification {
	msg := fmt.Sprintf("Only %s free on %s (threshold %s).", size.Format(vol.Free), vol.MountPoint, size.Format(threshold))
	if len(off) > 0 {
		var parts []string
		for i, o := range off {
			if i == 3 {
				break
			}
			parts = append(parts, fmt.Sprintf("%s %s", shortPath(o.Path), size.Format(o.Size)))
		}
		msg += " Top: " + strings.Join(parts, ", ")
	}
	return &notification{Title: "venik: low disk space", Message: msg}
}

func shortPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+"/") {
		return "~" + p[len(home):]
	}
	return p
}

func printCheck(r *checkResult) {
	state := "OK"
	if r.Low {
		state = "LOW"
	}
	fmt.Printf("%s: %s free of %s on %s (threshold %s)\n", state, size.Format(r.Free), size.Format(r.Total), r.MountPoint, size.Format(r.Threshold))
	if !r.Low {
		return
	}
	switch r.Action {
	case "cooldown":
		fmt.Printf("Skipped (cooldown): last alert/scan at %s.\n", r.LastNotified.Format(time.RFC3339))
	case "print-only":
		fmt.Printf("Would notify: [%s] %s\n", r.Notification.Title, r.Notification.Message)
	case "notified":
		fmt.Println("Notification sent.")
	}
	if r.SnapshotID != nil {
		fmt.Printf("Scanned %s, saved snapshot #%d\n", r.ScanRoot, *r.SnapshotID)
	}
	for _, o := range r.Offenders {
		fmt.Printf("  %10s  %s\n", size.Format(o.Size), o.Path)
	}
	if r.Error != "" {
		fmt.Println("error:", r.Error)
	}
}
