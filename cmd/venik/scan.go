package main

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/idsulik/venik/internal/config"
	"github.com/idsulik/venik/internal/explain"
	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/store"
	"github.com/idsulik/venik/internal/system"
)

type scanFlags struct {
	minSize       string
	saveThreshold string
	depth         int
	top           int
	excludes      []string
	apparent      bool
	crossFS       bool
	workers       int
	jsonOut       bool
	noColor       bool
	save          bool
	noSave        bool
	olderThan     string
	sortBy        string
	noCompare     bool
	noReclaim     bool
	explain       string
	explainDeep   bool
	explainModel  string
}

func newScanCmd() *cobra.Command { return scanCmd(&scanFlags{}) }

// scanCmd builds the command around f (tests read the parsed flags).
func scanCmd(f *scanFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "scan [path]",
		Short: "Show a tree of big files and directories under path (default: current dir)",
		Long: `Walk path in parallel and report every file >= --min-size and every directory
whose total >= --min-size, nested. Smaller items are folded into one
"(other: N files, X)" line per directory.

Symlinks are not followed, other filesystems are not entered (unless
--cross-fs), hard-linked files are counted once. Size is allocated disk
space by default (--apparent for logical file size).

With --save (or "always_save": true in the config) the result is stored as a
snapshot for 'venik growth'. Snapshots keep every item >= --save-threshold
(default 50M), which is usually lower than --min-size so that growth reports
"grew 80M -> 300M" instead of "new".

With --explain venik hands its result (paths, sizes, ages; never file
contents) to a local AI client, Claude Code or Codex CLI, and prints a
plain-language summary: where the space goes, what is safe to clean, what to
check first. --explain picks claude, then codex; --explain=codex chooses.
--deep adds rule-checked cleanup suggestions (as 'venik suggest'). The model
is the client's default unless --model or "explain": {"model": ...} is set.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "."
			if len(args) == 1 {
				path = config.ExpandHome(args[0])
			}
			opts, err := resolveScanOpts(cmd, f)
			if err != nil {
				return err
			}
			return runScan(opts, path)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.minSize, "min-size", config.DefaultMinSize, "report items at least this big (e.g. 100M, 1G, 500MiB, 1048576)")
	fl.StringVar(&f.saveThreshold, "save-threshold", config.DefaultSaveThreshold, "with --save: store items at least this big")
	fl.IntVar(&f.depth, "depth", 6, "max displayed nesting depth (0 = unlimited)")
	fl.IntVar(&f.top, "top", 15, "max children shown per directory (0 = unlimited)")
	fl.StringArrayVar(&f.excludes, "exclude", nil, "glob to skip: by name, by full path if it starts with '/', else by trailing path components (repeatable)")
	fl.BoolVar(&f.apparent, "apparent", false, "use apparent file size (st_size) instead of allocated blocks")
	fl.BoolVar(&f.crossFS, "cross-fs", false, "descend into other mounted filesystems")
	fl.IntVar(&f.workers, "workers", 0, "concurrent directory readers (0 = 3 x GOMAXPROCS)")
	fl.BoolVar(&f.jsonOut, "json", false, "print machine-readable JSON")
	fl.BoolVar(&f.noColor, "no-color", false, "disable colors")
	fl.BoolVar(&f.save, "save", false, "store the result as a snapshot in the database")
	fl.BoolVar(&f.noSave, "no-save", false, "do not save even if always_save is set in the config")
	fl.StringVar(&f.olderThan, "older-than", "", "show only items not modified for this long (e.g. 90d, 6w) and the dirs leading to them")
	fl.StringVar(&f.sortBy, "sort", scan.SortSize, "order children by: size (biggest first) or age (least recently modified first)")
	fl.BoolVar(&f.noReclaim, "no-reclaimable", false, "skip reclaimable (APFS private) sizes: faster on trees with many clones")
	fl.BoolVar(&f.noCompare, "no-compare", false, "do not compare with the previous snapshot of this root")
	fl.StringVar(&f.explain, "explain", "", "after the scan, ask a local AI client for a plain-language summary: auto, claude or codex")
	fl.Lookup("explain").NoOptDefVal = "auto"
	fl.BoolVar(&f.explainDeep, "deep", false, "with --explain: include rule-checked cleanup suggestions (slower)")
	fl.StringVar(&f.explainModel, "model", "", "with --explain: model for the AI client (default: the client's default)")
	return cmd
}

// scanOpts are fully resolved scan settings (flags > config > defaults).
type scanOpts struct {
	minSize, saveThreshold int64
	depth, top             int
	excludes               []string
	apparent, crossFS      bool
	workers                int
	jsonOut, noColor       bool
	save                   bool
	olderThan              time.Duration // 0 = no filter
	sortBy                 string
	compare                bool   // annotate the tree with growth since the previous snapshot
	noReclaim              bool   // skip private sizes (background jobs never show them)
	explain                string // AI client for --explain ("" = off)
	explainDeep            bool
	explainModel           string
}

func resolveScanOpts(cmd *cobra.Command, f *scanFlags) (*scanOpts, error) {
	o := &scanOpts{
		depth: f.depth, top: f.top, apparent: f.apparent, crossFS: f.crossFS,
		workers: f.workers, jsonOut: f.jsonOut, noColor: f.noColor, sortBy: f.sortBy,
		compare: !f.noCompare, noReclaim: f.noReclaim,
		explain: f.explain, explainDeep: f.explainDeep, explainModel: pick(cmd, "model", f.explainModel, cfg.Explain.Model),
	}
	if o.explain == explain.Auto && cfg.Explain.Client != "" {
		o.explain = cfg.Explain.Client
	}
	if o.explain == "" && (f.explainDeep || cmd.Flags().Changed("model")) {
		return nil, fmt.Errorf("--deep and --model need --explain")
	}
	if o.explain != "" && o.jsonOut {
		return nil, fmt.Errorf("--explain cannot be combined with --json")
	}
	if o.sortBy != scan.SortSize && o.sortBy != scan.SortAge {
		return nil, fmt.Errorf("--sort must be size or age (got %q)", o.sortBy)
	}
	var err error
	if f.olderThan != "" {
		if o.olderThan, err = parseDurFlag("older-than", f.olderThan); err != nil {
			return nil, err
		}
	}
	if o.minSize, err = parseSizeFlag("min-size", pick(cmd, "min-size", f.minSize, cfg.MinSize)); err != nil {
		return nil, err
	}
	if o.saveThreshold, err = parseSizeFlag("save-threshold", pick(cmd, "save-threshold", f.saveThreshold, cfg.SaveThreshold)); err != nil {
		return nil, err
	}
	if !cmd.Flags().Changed("depth") && cfg.Depth != nil {
		o.depth = *cfg.Depth
	}
	if !cmd.Flags().Changed("top") && cfg.Top != nil {
		o.top = *cfg.Top
	}
	o.excludes = append(append([]string{}, cfg.Excludes...), f.excludes...)
	o.save = (f.save || cfg.AlwaysSave) && !f.noSave
	return o, nil
}

// doScan runs one scan (with progress line) and, if requested, saves it.
func doScan(o *scanOpts, path string) (*scan.Result, *store.Snapshot, error) {
	threshold := o.minSize
	if o.save && o.saveThreshold < threshold {
		threshold = o.saveThreshold
	}
	sc, err := scan.New(scan.Options{
		Root: path, Threshold: threshold, Apparent: o.apparent, CrossFS: o.crossFS,
		Excludes: o.excludes, Workers: o.workers, NoReclaim: o.noReclaim,
	})
	if err != nil {
		return nil, nil, err
	}
	stop := render.ProgressLine(sc)
	res := sc.Run()
	stop()
	if !o.save {
		return res, nil, nil
	}
	snap, err := saveSnapshot(res, o)
	return res, snap, err
}

func saveSnapshot(res *scan.Result, o *scanOpts) (*store.Snapshot, error) {
	st, err := openStore()
	if err != nil {
		return nil, err
	}
	defer st.Close()
	vol, err := system.Statfs(res.Root)
	if err != nil {
		warnf("statfs %s: %v", res.Root, err)
	}
	return st.Save(res, o.minSize, o.saveThreshold, vol.Free, vol.Total)
}

// previousSnapshot finds the snapshot to compare a scan of path with (same
// root, else the nearest ancestor root; same size mode). It never creates
// the database.
func previousSnapshot(path string, apparent bool) (*store.Snapshot, map[string]store.Entry) {
	dbPath, err := store.DefaultPath()
	if err != nil {
		return nil, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil, nil
	}
	root, err := resolveRoot(path)
	if err != nil {
		return nil, nil
	}
	st, err := store.Open(dbPath)
	if err != nil {
		warnf("compare: %v", err)
		return nil, nil
	}
	defer st.Close()
	mode := "allocated"
	if apparent {
		mode = "apparent"
	}
	prev, err := st.Covering(root, mode)
	if err != nil || prev == nil {
		return nil, nil
	}
	entries, err := st.Entries(prev.ID)
	if err != nil {
		warnf("compare: %v", err)
		return nil, nil
	}
	return prev, entries
}

func runScan(o *scanOpts, path string) error {
	var prev *store.Snapshot
	var prevEntries map[string]store.Entry
	if o.compare {
		prev, prevEntries = previousSnapshot(path, o.apparent) // before --save adds a new one
	}
	res, snap, err := doScan(o, path)
	if err != nil && res == nil {
		return err
	}
	var cutoff time.Time
	if o.olderThan > 0 {
		cutoff = time.Now().Add(-o.olderThan)
	}
	tree := res.Tree.PruneWith(scan.PruneOptions{MinSize: o.minSize, MaxDepth: o.depth, Top: o.top, Sort: o.sortBy, OlderThan: cutoff})
	var cmp *render.Compared
	if prev != nil {
		store.Annotate(tree, prev, prevEntries)
		cmp = &render.Compared{ID: prev.ID, CreatedAt: prev.CreatedAt, Root: prev.Root, SaveThreshold: prev.SaveThreshold}
	}
	if o.jsonOut {
		rep := buildReport(res, tree, o, cutoff)
		rep.ComparedWith = cmp
		if snap != nil {
			rep.SnapshotID = &snap.ID
		}
		if jerr := render.JSON(os.Stdout, rep); jerr != nil {
			return jerr
		}
		return err
	}
	st := render.StyleFor(os.Stdout, o.noColor)
	if cmp != nil {
		fmt.Println(st.Dim(render.ComparedLine(cmp, time.Now())))
	}
	render.Tree(os.Stdout, st, tree, render.TreeOptions{OlderThan: cutoff})
	render.Summary(os.Stdout, st, res, o.minSize)
	if snap != nil {
		fmt.Printf("Saved snapshot #%d (%d entries >= %s)\n", snap.ID, snap.Entries, size.Format(o.saveThreshold))
	}
	if o.explain != "" {
		if eerr := explainScan(o, res, tree); eerr != nil {
			return eerr
		}
	}
	return err
}

func buildReport(res *scan.Result, tree *scan.Node, o *scanOpts, cutoff time.Time) render.ScanReport {
	var older scan.UnixTime
	if !cutoff.IsZero() {
		older = scan.UnixTime(cutoff.Unix())
	}
	return render.ScanReport{
		SchemaVersion: 1,
		Root:          res.Root,
		MinSize:       o.minSize,
		SizeMode:      res.SizeMode,
		ScannedAt:     res.StartedAt,
		Options:       render.ReportOptions{Depth: o.depth, Top: o.top, Sort: o.sortBy, OlderThan: older, CrossFS: o.crossFS, Excludes: o.excludes},
		Stats:         res.Stats,
		Errors:        render.ReportErrors{Count: res.Stats.Errors, Samples: res.Errors},
		Tree:          tree,
	}
}
