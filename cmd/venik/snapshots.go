package main

import (
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/store"
)

func newSnapshotsCmd() *cobra.Command {
	var root string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "snapshots",
		Short: "List saved snapshots",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			if root != "" {
				if root, err = resolveRoot(root); err != nil {
					return err
				}
			}
			list, err := st.List(root, time.Time{})
			if err != nil {
				return err
			}
			if jsonOut {
				return render.JSON(os.Stdout, map[string]any{"schema_version": 1, "db": st.Path(), "snapshots": list})
			}
			if len(list) == 0 {
				fmt.Printf("No snapshots in %s. Create one with: venik scan <path> --save\n", st.Path())
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
			fmt.Fprintln(tw, "ID\tTIME\tTOTAL\tFILES\tENTRIES\tFS FREE\tERRORS\t\tROOT")
			for _, s := range list {
				fmt.Fprintf(tw, "%d\t%s\t%s\t%d\t%d\t%s\t%d\t\t%s\n", s.ID, s.CreatedAt.Format("2006-01-02 15:04"),
					size.Format(s.TotalSize), s.Files, s.Entries, size.Format(s.FSFree), s.Errors, s.Root)
			}
			tw.Flush()
			fmt.Printf("\n%d snapshots in %s\n", len(list), st.Path())
			return nil
		},
	}
	cmd.Flags().StringVar(&root, "root", "", "only snapshots of this root")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	cmd.AddCommand(newPruneCmd())
	return cmd
}

func newPruneCmd() *cobra.Command {
	var keep int
	var olderThan string
	var dryRun, jsonOut bool
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Delete old snapshots (default: keep 30 days, then one per ISO week per root)",
		Long: `Delete old snapshots. Without flags the default retention policy applies:
every snapshot from the last 30 days is kept; older ones are thinned to the
newest snapshot per ISO week per root. --keep and --older-than replace the
default policy (they can be combined).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p := store.DefaultPrunePolicy
			if keep > 0 || olderThan != "" {
				p = store.PrunePolicy{Keep: keep}
				if olderThan != "" {
					d, err := parseDurFlag("older-than", olderThan)
					if err != nil {
						return err
					}
					p.OlderThan = d
				}
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			del, err := prune(st, p, dryRun)
			if err != nil {
				return err
			}
			if jsonOut {
				return render.JSON(os.Stdout, map[string]any{"schema_version": 1, "dry_run": dryRun, "deleted": del})
			}
			verb := "Deleted"
			if dryRun {
				verb = "Would delete"
			}
			fmt.Printf("%s %d snapshot(s)\n", verb, len(del))
			for _, s := range del {
				fmt.Printf("  #%d  %s  %s\n", s.ID, s.CreatedAt.Format("2006-01-02 15:04"), s.Root)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&keep, "keep", 0, "keep only the newest N snapshots per root")
	cmd.Flags().StringVar(&olderThan, "older-than", "", "delete snapshots older than this (e.g. 90d, 12w)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only show what would be deleted")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	return cmd
}

// prune applies a policy and returns the affected snapshots.
func prune(st *store.Store, p store.PrunePolicy, dryRun bool) ([]*store.Snapshot, error) {
	del, err := st.PlanPrune(p, time.Now())
	if err != nil || dryRun || len(del) == 0 {
		if del == nil {
			del = []*store.Snapshot{}
		}
		return del, err
	}
	ids := make([]int64, len(del))
	for i, s := range del {
		ids[i] = s.ID
	}
	if err := st.Delete(ids); err != nil {
		return nil, err
	}
	return del, nil
}
