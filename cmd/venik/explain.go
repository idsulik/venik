package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/idsulik/venik/internal/explain"
	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/size"
)

// explainTimeout bounds one AI answer.
const explainTimeout = 5 * time.Minute

// aiNode is a compact scan node for the model: human sizes and ages instead
// of raw numbers, empty fields dropped.
type aiNode struct {
	Path        string   `json:"path"`
	Kind        string   `json:"kind"`
	Size        string   `json:"size"`
	Reclaimable string   `json:"freed_if_deleted,omitempty"`
	Unmodified  string   `json:"unmodified_for,omitempty"`
	Category    string   `json:"category,omitempty"`
	WorktreeOf  string   `json:"git_worktree_of,omitempty"`
	Growth      string   `json:"growth_since_last_snapshot,omitempty"`
	Small       string   `json:"smaller_items_folded,omitempty"`
	Partial     bool     `json:"partly_unreadable,omitempty"`
	Children    []aiNode `json:"children,omitempty"`
}

func toAINode(n *scan.Node, now time.Time) aiNode {
	a := aiNode{Path: n.Path, Kind: n.Kind, Size: size.Format(n.Size), Category: n.Category, WorktreeOf: n.WorktreeOf, Partial: n.Partial}
	if n.Reclaimable > 0 && n.Reclaimable < n.Size*9/10 {
		a.Reclaimable = size.Format(n.Reclaimable)
	}
	if n.NewestMtime != 0 {
		a.Unmodified = render.Age(now.Sub(n.NewestMtime.Time()))
	}
	switch {
	case n.New:
		a.Growth = "new"
	case n.Delta != nil && *n.Delta != 0:
		a.Growth = size.FormatSigned(*n.Delta)
	}
	if n.OtherSize > 0 {
		a.Small = fmt.Sprintf("%s in %d files, %d dirs", size.Format(n.OtherSize), n.OtherCount, n.OtherDirs)
	}
	for _, c := range n.Children {
		a.Children = append(a.Children, toAINode(c, now))
	}
	return a
}

// aiSuggestion is a numbered suggestion as `venik suggest` shows it.
type aiSuggestion struct {
	N           int      `json:"n"`
	Title       string   `json:"title"`
	Safety      string   `json:"safety"`
	Size        string   `json:"size"`
	Reclaimable string   `json:"freed_if_deleted,omitempty"`
	Unmodified  string   `json:"unmodified_for,omitempty"`
	Paths       []string `json:"paths"`
	Facts       []string `json:"facts,omitempty"`
	Why         string   `json:"why"`
	How         string   `json:"how"`
	Commands    []string `json:"commands,omitempty"`
}

func toAISuggestions(groups []viewGroup, now time.Time) []aiSuggestion {
	var out []aiSuggestion
	for _, g := range groups {
		for _, it := range g.Items {
			s := it.S
			a := aiSuggestion{N: it.N, Title: s.Title, Safety: s.Safety, Size: size.Format(s.Size), Paths: s.Paths, Why: s.Why, How: s.How, Commands: s.Commands}
			if s.Reclaimable != nil && *s.Reclaimable < s.Size*9/10 {
				a.Reclaimable = size.Format(*s.Reclaimable)
			}
			if s.NewestMtime != 0 {
				a.Unmodified = render.Age(now.Sub(s.NewestMtime.Time()))
			}
			for _, f := range s.Facts {
				a.Facts = append(a.Facts, f.Key+": "+f.Value)
			}
			out = append(out, a)
		}
	}
	return out
}

// aiPayload is everything the model gets.
type aiPayload struct {
	Root            string         `json:"scanned_root"`
	Used            string         `json:"total_scanned"`
	Files           int64          `json:"files"`
	UnreadablePaths int64          `json:"unreadable_paths"`
	Status          statusReport   `json:"status"`
	Tree            aiNode         `json:"tree"`
	Suggestions     []aiSuggestion `json:"suggestions,omitempty"`
}

// explainScan asks the local AI client to explain a finished scan; deep adds
// rule-checked suggestions (`venik suggest`).
func explainScan(o *scanOpts, res *scan.Result, tree *scan.Node) error {
	client, bin, err := explain.Pick(o.explain, func(n string) (string, error) { return exec.LookPath(n) })
	if err != nil {
		return err
	}
	now := time.Now()
	p := aiPayload{
		Root: res.Root, Used: size.Format(res.Tree.Size), Files: res.Stats.Files, UnreadablePaths: res.Stats.Errors,
		Status: collectStatus(false), Tree: toAINode(tree, now),
	}
	if o.explainDeep {
		reg, err := buildRegistry()
		if err != nil {
			return err
		}
		_, groups, err := runSuggest(reg, o.minSize, 2*time.Minute, nil)
		if err != nil {
			return err
		}
		p.Suggestions = toAISuggestions(groups, now)
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	model := o.explainModel
	label := client
	if model != "" {
		label += ", " + model
	}
	st := render.StyleFor(os.Stdout, o.noColor)
	fmt.Println()
	fmt.Println(st.Dim(fmt.Sprintf("Sending paths, sizes and ages (no file contents, %s) to %s…", size.Format(int64(len(data))), label)))
	stop := render.Spinner("asking " + client)
	answer, err := explain.Ask(context.Background(), explain.ExecRun, client, bin, model, explain.Prompt(data, o.explainDeep), explainTimeout)
	stop()
	if err != nil {
		return fmt.Errorf("--explain: %w", err)
	}
	fmt.Println()
	fmt.Println(st.Bold("AI summary (" + label + ")"))
	fmt.Println(answer)
	if o.explainDeep {
		fmt.Println(st.Dim("\nNumbers refer to `venik suggest show <#>`. venik never deletes anything."))
	}
	return nil
}
