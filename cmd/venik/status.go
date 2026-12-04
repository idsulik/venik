package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/idsulik/venik/internal/docker"
	"github.com/idsulik/venik/internal/macos"
	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/size"
)

type statusReport struct {
	SchemaVersion  int               `json:"schema_version"`
	GeneratedAt    time.Time         `json:"generated_at"`
	Volumes        []macos.Volume    `json:"volumes"`
	VolumesError   string            `json:"volumes_error,omitempty"`
	FullDiskAccess macos.FDAStatus   `json:"full_disk_access"`
	TimeMachine    macos.TMSnapshots `json:"time_machine_local_snapshots"`
	Locations      []macos.Location  `json:"locations"`
	Docker         docker.Status     `json:"docker"`
}

func newStatusCmd() *cobra.Command {
	var jsonOut, noSizes, noColor bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Free space per volume plus macOS hot spots (TM snapshots, caches, tmp, Docker, ...)",
		Long: `Show free/total space of mounted local volumes and a best-effort report of
places that commonly eat space on macOS: local Time Machine snapshots,
/private/tmp, this user's /private/var/folders, ~/Library/Caches, Xcode
DerivedData, CoreSimulator, the Docker Desktop disk image, ~/.Trash and
~/Downloads. Missing or unreadable locations are reported with a note.

Free space is what statfs reports as available; Finder may show more because
it also counts "purgeable" space (e.g. local snapshots, iCloud caches).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rep := collectStatus(!noSizes)
			if jsonOut {
				return render.JSON(os.Stdout, rep)
			}
			st := render.StyleFor(os.Stdout, noColor)
			printStatus(st, &rep, noSizes)
			printDocker(st, rep.Docker)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	cmd.Flags().BoolVar(&noSizes, "no-sizes", false, "skip measuring known locations (fast)")
	cmd.Flags().BoolVar(&noColor, "no-color", false, "disable colors")
	return cmd
}

func printStatus(s render.Style, r *statusReport, noSizes bool) {
	fmt.Println(s.Bold("Volumes"))
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  MOUNT\tTOTAL\tFREE\tUSED\tFS\tDEVICE")
	for _, v := range r.Volumes {
		free := size.Format(v.Free)
		if v.Total > 0 && float64(v.Free)/float64(v.Total) < 0.1 {
			free += " (low)" // no color here: escape codes break tabwriter alignment
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%.1f%%\t%s\t%s\n", v.MountPoint, size.Format(v.Total), free, v.UsedPct, v.FSType, v.Device)
	}
	tw.Flush()
	if r.VolumesError != "" {
		fmt.Println("  error:", r.VolumesError)
	}

	fmt.Println()
	fda := r.FullDiskAccess
	switch {
	case fda.LikelyMissing:
		fmt.Printf("%s %s: cannot read %s\n", s.Bold("Full Disk Access:"), s.Yellow("likely missing"), strings.Join(fda.Denied, ", "))
		fmt.Println("  Grant it in System Settings > Privacy & Security > Full Disk Access (to the venik binary for")
		fmt.Println("  launchd jobs, to your terminal app for interactive use), otherwise some dirs are skipped.")
	case len(fda.Checked) == 0:
		fmt.Printf("%s unknown (no protected dirs to probe)\n", s.Bold("Full Disk Access:"))
	default:
		fmt.Printf("%s %s\n", s.Bold("Full Disk Access:"), s.Green("ok"))
	}

	tm := r.TimeMachine
	fmt.Printf("%s ", s.Bold("Time Machine local snapshots:"))
	if !tm.Available {
		fmt.Println(s.Dim(tm.Note))
	} else {
		fmt.Printf("%d\n", tm.Count)
		for _, n := range tm.Names {
			fmt.Println("  " + s.Dim(n))
		}
		if tm.Count > 0 {
			fmt.Println(s.Dim("  (size not reported by tmutil; macOS frees them under pressure, or: tmutil deletelocalsnapshots <date>)"))
		}
	}
	if noSizes {
		return
	}
	fmt.Println()
	fmt.Println(s.Bold("Known locations"))
	tw = tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  SIZE\tFILES\tNAME\tPATH\tNOTE")
	for _, l := range r.Locations {
		sz, files := "-", "-"
		if l.Exists {
			sz, files = size.Format(l.Size), fmt.Sprint(l.Files)
			if l.Unreadable {
				sz, files = "?", "?"
			} else if l.Partial {
				sz = ">=" + sz
			}
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", sz, files, l.Name, l.Path, s.Dim(l.Note))
	}
	tw.Flush()
}

func printDocker(s render.Style, d docker.Status) {
	fmt.Println()
	fmt.Printf("%s ", s.Bold("Docker:"))
	switch {
	case d.DaemonRunning:
		fmt.Println(s.Green("daemon running"))
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  TYPE\tTOTAL\tACTIVE\tSIZE\tRECLAIMABLE")
		for _, r := range d.SystemDF {
			fmt.Fprintf(tw, "  %s\t%d\t%d\t%s\t%s\n", r.Type, r.TotalCount, r.Active, r.SizeText, r.ReclaimText)
		}
		tw.Flush()
		fmt.Println(s.Dim("  (clean up: docker builder prune, docker image prune -a, docker container prune; volumes may hold data)"))
	case d.CLIInstalled:
		fmt.Println(s.Yellow(d.Error))
	default:
		fmt.Println(s.Dim(d.Error))
	}
	for _, img := range d.DiskImages {
		fmt.Printf("  disk image: %s allocated of %s apparent  %s\n", size.Format(img.Allocated), size.Format(img.Apparent), shortPath(img.Path))
	}
	if d.Note != "" {
		fmt.Println(s.Dim("  " + d.Note))
	}
}

// collectStatus gathers volumes, FDA, local snapshots, Docker and (with
// measure) the sizes of known hot spots.
func collectStatus(measure bool) statusReport {
	rep := statusReport{SchemaVersion: 1, GeneratedAt: time.Now(), Locations: []macos.Location{}}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); rep.TimeMachine = macos.LocalSnapshots(context.Background()) }()
	wg.Add(1)
	go func() {
		defer wg.Done()
		home, _ := os.UserHomeDir()
		rep.Docker = docker.GetStatus(context.Background(), docker.ExecRun, home)
	}()
	if measure {
		wg.Add(1)
		go func() { defer wg.Done(); rep.Locations = macos.MeasureLocations() }()
	}
	vols, err := macos.Volumes()
	if err != nil {
		rep.VolumesError = err.Error()
	}
	rep.Volumes = vols
	if rep.Volumes == nil {
		rep.Volumes = []macos.Volume{}
	}
	rep.FullDiskAccess = macos.CheckFDA()
	wg.Wait()
	return rep
}
