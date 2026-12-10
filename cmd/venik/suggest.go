package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/idsulik/venik/internal/config"
	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
	"github.com/idsulik/venik/internal/suggest/rules"
)

type suggestReport struct {
	SchemaVersion int       `json:"schema_version"`
	GeneratedAt   time.Time `json:"generated_at"`
	MinSize       int64     `json:"min_size"`
	*suggest.Report
}

func newSuggestCmd() *cobra.Command {
	var (
		jsonOut, noColor, listRules, commands bool
		minSizeStr                            string
		only, safetyFilter                    []string
		timeout                               string
	)
	cmd := &cobra.Command{
		Use:   "suggest",
		Short: "Rule-based cleanup suggestions (never deletes anything)",
		Long: `Check well-known space hogs and print cleanup suggestions grouped by safety
(safe, review, risky) and by rule, biggest first, one numbered line each.
"venik suggest show <#>" prints the full why/how/evidence/commands of an
item from the last run; --commands prints the cleanup commands as a script
to review. venik never runs these commands.

Rules are declarative (built-in table and user rules from the config,
"suggest": {"rules": [...], "disable": [...]}) or code rules for cases that
need logic (simulator runtimes, Homebrew orphans, app leftovers, stale
project dependencies, Docker, Android, code-signing clones).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := buildRegistry()
			if err != nil {
				return err
			}
			if len(only) > 0 {
				if err := reg.Only(only); err != nil {
					return err
				}
			}
			if listRules {
				return printRules(reg, jsonOut)
			}
			safeties, err := parseSafetyFilter(safetyFilter)
			if err != nil {
				return err
			}
			minSize, err := parseSizeFlag("min-size", minSizeStr)
			if err != nil {
				return err
			}
			rt, err := parseDurFlag("timeout", timeout)
			if err != nil {
				return err
			}
			rep, groups, err := runSuggest(reg, minSize, rt, safeties)
			if err != nil {
				return err
			}
			out := suggestReport{SchemaVersion: 1, GeneratedAt: time.Now(), MinSize: minSize, Report: rep}
			switch {
			case jsonOut:
				return render.JSON(os.Stdout, out)
			case commands:
				printCommands(os.Stdout, groups)
			default:
				printSuggestions(os.Stdout, render.StyleFor(os.Stdout, noColor), groups, rep, minSize, termWidth(os.Stdout), time.Now())
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	fl.BoolVar(&noColor, "no-color", false, "disable colors")
	fl.StringVar(&minSizeStr, "min-size", "100M", "ignore candidates smaller than this")
	fl.BoolVar(&listRules, "list-rules", false, "list rules (id, kind, enabled) and exit")
	fl.StringArrayVar(&only, "rule", nil, "run only this rule id (repeatable)")
	fl.StringVar(&timeout, "timeout", "2m", "per-rule time limit")
	fl.BoolVar(&commands, "commands", false, "print the cleanup commands as a script to review (never runs them)")
	fl.StringSliceVar(&safetyFilter, "safety", nil, "only these safety levels: safe, review, risky (comma-separated)")
	cmd.AddCommand(newSuggestShowCmd())
	return cmd
}

func newSuggestShowCmd() *cobra.Command {
	var noColor bool
	cmd := &cobra.Command{
		Use:   "show <#|id>...",
		Short: "Show why, how, evidence and commands of suggestions from the last run",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ls, err := loadLastSuggest()
			if err != nil {
				return err
			}
			items, err := selectItems(ls, args)
			if err != nil {
				return err
			}
			st := render.StyleFor(os.Stdout, noColor)
			fmt.Println(st.Dim(fmt.Sprintf("from the run %s ago", render.Age(time.Since(ls.GeneratedAt)))))
			printShow(os.Stdout, st, items, termWidth(os.Stdout), time.Now())
			return nil
		},
	}
	cmd.Flags().BoolVar(&noColor, "no-color", false, "disable colors")
	return cmd
}

// runSuggest checks the rules, numbers the result and saves it for
// `suggest show`.
func runSuggest(reg *suggest.Registry, minSize int64, ruleTimeout time.Duration, safeties map[string]bool) (*suggest.Report, []viewGroup, error) {
	env, err := realEnv(minSize)
	if err != nil {
		return nil, nil, err
	}
	stop := render.Spinner("checking rules")
	rep := reg.Run(context.Background(), env, suggest.RunOptions{RuleTimeout: ruleTimeout})
	stop()
	rep = filterSafety(rep, safeties)
	groups := buildView(rep, ruleTitles(reg))
	if err := saveLastSuggest(groups, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "warning: could not save suggestions for `suggest show`:", err)
	}
	return rep, groups, nil
}

func parseSafetyFilter(vals []string) (map[string]bool, error) {
	if len(vals) == 0 {
		return nil, nil
	}
	m := map[string]bool{}
	for _, v := range vals {
		v = strings.ToLower(strings.TrimSpace(v))
		if !suggest.ValidSafety(v) {
			return nil, fmt.Errorf("--safety: unknown level %q (want safe, review, risky)", v)
		}
		m[v] = true
	}
	return m, nil
}

// filterSafety keeps only the selected safety levels and recomputes totals.
func filterSafety(rep *suggest.Report, keep map[string]bool) *suggest.Report {
	if keep == nil {
		return rep
	}
	out := *rep
	out.Suggestions = []suggest.Suggestion{}
	out.RiskySize = 0
	for _, s := range rep.Suggestions {
		if keep[s.Safety] {
			out.Suggestions = append(out.Suggestions, s)
			if s.Safety == suggest.Risky {
				out.RiskySize += s.Effective()
			}
		}
	}
	out.TotalSize, out.TotalReclaimable = suggest.Totals(out.Suggestions)
	return &out
}

func ruleTitles(reg *suggest.Registry) map[string]string {
	m := map[string]string{}
	for _, e := range reg.Entries() {
		if t, ok := e.Rule.(suggest.Titled); ok {
			m[e.Rule.ID()] = t.Title()
		}
	}
	return m
}

// buildRegistry merges built-in declarative rules, code rules and user rules
// from the config (same id replaces), then applies suggest.disable.
func buildRegistry() (*suggest.Registry, error) {
	reg := suggest.NewRegistry()
	for _, r := range suggest.BuiltinRules() {
		reg.Add(r, suggest.KindBuiltin)
	}
	for _, r := range rules.All() {
		reg.Add(r, suggest.KindCode)
	}
	if len(cfg.Suggest.Rules) > 0 {
		raw, _ := json.Marshal(cfg.Suggest.Rules)
		user, err := suggest.ParseRules(raw)
		if err != nil {
			return nil, fmt.Errorf("config suggest.rules: %w", err)
		}
		for _, r := range user {
			reg.Add(r, suggest.KindUser)
		}
	}
	if err := reg.Disable(cfg.Suggest.Disable); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return reg, nil
}

func realEnv(minSize int64) (*suggest.Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	roots := cfg.Suggest.ProjectRoots
	if len(roots) == 0 {
		roots = []string{"~"}
		if fi, err := os.Stat(filepath.Join(home, "Development")); err == nil && fi.IsDir() {
			roots = []string{"~/Development"}
		}
	}
	for i, r := range roots {
		roots[i] = config.ExpandHome(r)
	}
	wtRoots := cfg.Suggest.WorktreeRoots
	if len(wtRoots) == 0 {
		if fi, err := os.Stat(filepath.Join(home, "Development")); err == nil && fi.IsDir() {
			wtRoots = append(wtRoots, filepath.Join(home, "Development"))
		}
		if runtime.GOOS == "linux" {
			wtRoots = append(wtRoots, os.TempDir())
		} else {
			wtRoots = append(wtRoots, "/private/tmp")
		}
		if t := os.Getenv("TMPDIR"); runtime.GOOS == "darwin" && t != "" {
			if r, err := filepath.EvalSymlinks(t); err == nil {
				t = r
			}
			wtRoots = append(wtRoots, filepath.Dir(filepath.Clean(t)))
		}
	}
	for i, r := range wtRoots {
		wtRoots[i] = config.ExpandHome(r)
	}
	fresh, err := optDur("suggest.deps_fresh", cfg.Suggest.DepsFresh)
	if err != nil {
		return nil, err
	}
	old, err := optDur("suggest.deps_old", cfg.Suggest.DepsOld)
	if err != nil {
		return nil, err
	}
	sessions, err := optDur("suggest.sessions_older", cfg.Suggest.SessionsOlder)
	if err != nil {
		return nil, err
	}
	return &suggest.Env{
		Home:          home,
		Getenv:        os.Getenv,
		Run:           suggest.ExecRunner{Timeout: 30 * time.Second},
		Measure:       suggest.ScanMeasure,
		LookPath:      func(n string) bool { _, err := exec.LookPath(n); return err == nil },
		Now:           time.Now,
		MinSize:       minSize,
		ProjectRoots:  roots,
		DepsFresh:     fresh,
		DepsOld:       old,
		SessionsOlder: sessions,
		WorktreeRoots: wtRoots,
	}, nil
}

func printRules(reg *suggest.Registry, jsonOut bool) error {
	type row struct {
		ID        string `json:"id"`
		Kind      string `json:"kind"`
		Enabled   bool   `json:"enabled"`
		Overrides bool   `json:"overrides_builtin"`
		Title     string `json:"title,omitempty"`
	}
	var rows []row
	for _, e := range reg.Entries() {
		r := row{ID: e.Rule.ID(), Kind: e.Kind, Enabled: e.Enabled, Overrides: e.Overrides}
		if t, ok := e.Rule.(suggest.Titled); ok {
			r.Title = t.Title()
		}
		rows = append(rows, r)
	}
	if jsonOut {
		return render.JSON(os.Stdout, rows)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tENABLED\tTITLE")
	for _, r := range rows {
		kind := r.Kind
		if r.Overrides {
			kind += " (overrides)"
		}
		en := "yes"
		if !r.Enabled {
			en = "no"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, kind, en, r.Title)
	}
	return tw.Flush()
}

// optDur parses an optional config duration ("14d"); empty means zero.
func optDur(name, v string) (time.Duration, error) {
	if v == "" {
		return 0, nil
	}
	d, err := size.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("config %s: %w", name, err)
	}
	return d, nil
}
