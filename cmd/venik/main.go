// Command venik is a disk-usage analyzer for macOS and Linux: it finds what occupies
// space (including hidden places), tracks growth over time via snapshots and
// warns when free space runs low. Every command supports --json.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var version = "dev"

func main() {
	root := &cobra.Command{
		Use:               "venik",
		Short:             "Find what eats your disk space, track growth, warn on low space",
		Version:           version,
		SilenceUsage:      true,
		SilenceErrors:     true,
		PersistentPreRunE: loadConfig,
	}
	root.AddCommand(newSessionsCmd("codex"), newSessionsCmd("claude"), newMenuCmd(), newScanCmd(), newSnapshotsCmd(), newGrowthCmd(), newStatusCmd(), newSuggestCmd(), newWatchCmd(), newScheduleCmd())
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "venik:", err)
		os.Exit(1)
	}
}
