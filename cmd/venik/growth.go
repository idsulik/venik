package main

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/store"
)

func newGrowthCmd() *cobra.Command {
	var (
		since, minDelta string
		from, to        int64
		limit           int
		jsonOut         bool
		noColor         bool
	)
	cmd := &cobra.Command{
		Use:   "growth [path]",
		Short: "Show what grew or shrank between snapshots of the same root",
		Long: `Compare the earliest and the latest snapshot of a root within --since
(default 30d), or two explicit snapshots (--from/--to ids). Without a path,
the root of the most recent snapshot is used.

Only items >= the snapshot's save threshold are stored, so "new" means "absent
or below the save threshold before" and "gone" means "absent or below the save
threshold now".`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			md, err := parseSizeFlag("min-delta", minDelta)
			if err != nil {
				return err
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			var a, b *store.Snapshot
			if from != 0 || to != 0 {
				if from == 0 || to == 0 {
					return errors.New("--from and --to must be used together")
				}
				if a, err = st.Get(from); err != nil {
					return err
				}
				if b, err = st.Get(to); err != nil {
					return err
				}
				if a.Root != b.Root {
					warnf("snapshots have different roots (%s vs %s)", a.Root, b.Root)
				}
			} else {
				a, b, err = pickWindow(st, args, since)
				if err != nil {
					return err
				}
			}
			g, err := st.Compare(a, b, md)
			if err != nil {
				return err
			}
			total := len(g.Changes)
			if limit > 0 && len(g.Changes) > limit {
				g.Changes = g.Changes[:limit]
			}
			if jsonOut {
				return render.JSON(os.Stdout, growthReport{
					SchemaVersion: 1, Root: b.Root, MinDelta: md, TotalChanges: total,
					TotalPerDay: store.PerDay(g.TotalDelta, g.Days), Growth: g,
				})
			}
			printGrowth(render.StyleFor(os.Stdout, noColor), g, total)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&since, "since", "30d", "time window (e.g. 7d, 2w, 12h)")
	fl.Int64Var(&from, "from", 0, "older snapshot id")
	fl.Int64Var(&to, "to", 0, "newer snapshot id")
	fl.StringVar(&minDelta, "min-delta", "10M", "hide changes smaller than this")
	fl.IntVar(&limit, "limit", 30, "max rows (0 = all)")
	fl.BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	fl.BoolVar(&noColor, "no-color", false, "disable colors")
	return cmd
}

func pickWindow(st *store.Store, args []string, since string) (*store.Snapshot, *store.Snapshot, error) {
	d, err := parseDurFlag("since", since)
	if err != nil {
		return nil, nil, err
	}
	var root string
	if len(args) == 1 {
		if root, err = resolveRoot(args[0]); err != nil {
			return nil, nil, err
		}
	} else {
		latest, err := st.Latest("")
		if err != nil {
			return nil, nil, err
		}
		if latest == nil {
			return nil, nil, errors.New("no snapshots yet; run: venik scan <path> --save")
		}
		root = latest.Root
	}
	list, err := st.List(root, time.Now().Add(-d))
	if err != nil {
		return nil, nil, err
	}
	if len(list) < 2 {
		return nil, nil, fmt.Errorf("need at least 2 snapshots of %s within %s (have %d); run: venik scan %s --save", root, since, len(list), root)
	}
	return list[0], list[len(list)-1], nil
}

func printGrowth(s render.Style, g *store.Growth, total int) {
	a, b := g.From, g.To
	fmt.Printf("%s %s\n", s.Bold("Growth of"), s.Bold(b.Root))
	fmt.Printf("from #%d (%s) to #%d (%s), %.1f days\n", a.ID, a.CreatedAt.Format("2006-01-02 15:04"),
		b.ID, b.CreatedAt.Format("2006-01-02 15:04"), g.Days)
	fmt.Printf("total: %s -> %s (%s, %s)   fs free: %s -> %s (%s)\n\n",
		size.Format(a.TotalSize), size.Format(b.TotalSize), colorDelta(s, g.TotalDelta),
		rateText(store.PerDay(g.TotalDelta, g.Days), g.Days),
		size.Format(a.FSFree), size.Format(b.FSFree), size.FormatSigned(g.FreeDelta))
	if len(g.Changes) == 0 {
		fmt.Println("No changes above --min-delta.")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DELTA\tPER DAY\tOLD\tNEW\tSTATUS\tPATH")
	for _, c := range g.Changes {
		old, nw := size.Format(c.OldSize), size.Format(c.NewSize)
		if c.OldMissing {
			old = "<" + size.Format(a.SaveThreshold)
		}
		if c.NewMissing {
			nw = "<" + size.Format(b.SaveThreshold)
		}
		path := c.Path
		if c.Kind == "dir" {
			path += "/"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", size.FormatSigned(c.Delta), rateText(c.PerDay, g.Days),
			old, nw, c.Status, path)
	}
	tw.Flush()
	if total > len(g.Changes) {
		fmt.Printf("... %d more (use --limit 0)\n", total-len(g.Changes))
	}
}

func colorDelta(s render.Style, d int64) string {
	t := size.FormatSigned(d)
	if d > 0 {
		return s.Red(t)
	}
	return s.Green(t)
}

// growthReport is the JSON document of `venik growth --json`.
type growthReport struct {
	SchemaVersion int           `json:"schema_version"`
	Root          string        `json:"root"`
	MinDelta      int64         `json:"min_delta"`
	TotalChanges  int           `json:"total_changes"` // before --limit
	TotalPerDay   int64         `json:"total_delta_per_day"`
	Growth        *store.Growth `json:"growth"`
}

// rateText formats a per-day rate, or "—" when the window is too short for one.
func rateText(perDay int64, days float64) string {
	if days < store.MinRateDays {
		return "—"
	}
	return size.FormatSigned(perDay) + "/d"
}
