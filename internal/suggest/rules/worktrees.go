package rules

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
)

// Worktrees finds linked git worktrees: from a scan of env.WorktreeRoots
// (the scanner tags dirs whose .git is a file pointing into
// <repo>/.git/worktrees) and from the worktree metadata of every repository
// found, which also catches worktrees outside the roots and prunable
// metadata whose worktree dir is gone. Git is queried only for worktrees
// >= min size, with short timeouts and --no-optional-locks.
type Worktrees struct{}

// ID implements suggest.Rule.
func (Worktrees) ID() string { return "git-worktrees" }

// Title implements suggest.Titled.
func (Worktrees) Title() string { return "Forgotten git worktrees" }

// Git query time limits.
const (
	gitTimeout       = 3 * time.Second
	gitStatusTimeout = 5 * time.Second
)

type worktree struct {
	path, repo string
	locked     bool
	measure    *suggest.Measure
}

// Check implements suggest.Rule.
func (Worktrees) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	wts := map[string]*worktree{}
	repos := map[string]bool{}
	for _, root := range env.WorktreeRoots {
		if ctxDone(ctx) || !isDir(root) {
			continue
		}
		sc, err := scan.New(scan.Options{Root: root, Threshold: max(env.MinSize, 1), FindRepos: true, Workers: 8})
		if err != nil {
			continue
		}
		res := sc.Run()
		for _, r := range res.GitRepos {
			repos[r] = true
		}
		res.Tree.Walk(func(n *scan.Node) {
			if n.WorktreeOf == "" {
				return
			}
			m := suggest.Measure{Size: n.Size, Reclaimable: n.Reclaimable, ReclaimKnown: res.Stats.ReclaimableKnown,
				Files: n.Files, Partial: n.Partial}
			if n.NewestMtime > 0 {
				m.Newest = n.NewestMtime.Time()
			}
			wts[n.Path] = &worktree{path: n.Path, repo: n.WorktreeOf, measure: &m}
			repos[n.WorktreeOf] = true
		})
	}

	var res []suggest.Suggestion
	repoList := make([]string, 0, len(repos))
	for r := range repos {
		repoList = append(repoList, r)
	}
	sort.Strings(repoList)
	for _, repo := range repoList {
		var prunable []string
		meta := filepath.Join(repo, ".git", "worktrees")
		if !isDir(meta) {
			meta = filepath.Join(repo, "worktrees") // bare repository
		}
		for _, name := range listDir(meta) {
			data, err := os.ReadFile(filepath.Join(meta, name, "gitdir"))
			if err != nil {
				continue
			}
			wt := filepath.Dir(strings.TrimSpace(string(data))) // gitdir points to <worktree>/.git
			if !isDir(wt) {
				prunable = append(prunable, name+" ("+wt+")")
				continue
			}
			w, ok := wts[wt]
			if !ok {
				w = &worktree{path: wt, repo: repo}
				wts[wt] = w
			}
			_, err = os.Lstat(filepath.Join(meta, name, "locked"))
			w.locked = err == nil
		}
		if len(prunable) > 0 {
			res = append(res, suggest.Suggestion{
				ID: "git-worktrees:prune:" + repo, Title: "Stale worktree metadata in " + base(repo),
				Paths: []string{meta}, Safety: suggest.Safe, Reclaimable: new(int64), // metadata only: tiny
				Why:      "The worktree directories were deleted, but the repository still lists them (and keeps their branches checked out).",
				How:      "git -C " + suggest.ShellQuote(repo) + " worktree prune",
				Commands: []string{"git -C " + suggest.ShellQuote(repo) + " worktree prune"},
				Label:    base(repo),
				Evidence: []string{"missing worktree dirs: " + strings.Join(prunable, ", ")},
			})
		}
	}

	paths := make([]string, 0, len(wts))
	for p := range wts {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	now := env.Now()
	for _, p := range paths {
		if ctxDone(ctx) {
			return res, ctx.Err()
		}
		w := wts[p]
		if w.measure == nil {
			m, err := env.Measure(p)
			if err != nil {
				continue
			}
			w.measure = &m
		}
		if w.measure.Size < env.MinSize || w.measure.Size == 0 {
			continue
		}
		res = append(res, inspectWorktree(ctx, env, w, now))
	}
	return res, nil
}

// inspectWorktree classifies one worktree with a few bounded git queries.
func inspectWorktree(ctx context.Context, env *suggest.Env, w *worktree, now time.Time) suggest.Suggestion {
	git := func(t time.Duration, dir string, args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, t)
		defer cancel()
		out, err := env.Run.Run(c, "git", append([]string{"--no-optional-locks", "-C", dir}, args...)...)
		return strings.TrimSpace(string(out)), err
	}
	var ev []string
	branch, _ := git(gitTimeout, w.path, "rev-parse", "--abbrev-ref", "HEAD")
	head, _ := git(gitTimeout, w.path, "rev-parse", "HEAD")
	switch branch {
	case "":
		ev = append(ev, "branch: unknown")
	case "HEAD":
		ev = append(ev, "detached HEAD")
	default:
		ev = append(ev, "branch "+branch)
	}

	merged := "unknown"
	if def := defaultBranch(git, w.repo); def != "" && head != "" {
		_, err := git(gitTimeout, w.repo, "merge-base", "--is-ancestor", head, def)
		switch code := exitCode(err); {
		case err == nil:
			merged = "yes"
		case code == 1:
			merged = "no"
		}
		ev = append(ev, "merged into "+def+": "+merged)
	} else {
		ev = append(ev, "merged: unknown (no default branch found)")
	}

	dirty := "unknown"
	out, err := git(gitStatusTimeout, w.path, "status", "--porcelain", "--untracked-files=normal")
	if err == nil {
		if out == "" {
			dirty = "no"
		} else {
			dirty = "yes"
			ev = append(ev, fmt.Sprintf("dirty: %d changed/untracked files", len(lines(out))))
		}
	}
	if dirty != "yes" {
		ev = append(ev, "dirty: "+dirty)
	}
	if ct, err := git(gitTimeout, w.path, "log", "-1", "--format=%ct"); err == nil {
		if sec, err := strconv.ParseInt(ct, 10, 64); err == nil {
			ev = append(ev, "last commit "+daysAgo(now, time.Unix(sec, 0))+" ago")
		}
	}
	if !w.measure.Newest.IsZero() {
		ev = append(ev, "newest file change "+daysAgo(now, w.measure.Newest)+" ago")
	}
	if w.locked {
		ev = append(ev, "locked (git worktree lock)")
	}
	ev = append(ev, "worktree of "+w.repo)

	safety := suggest.Risky
	why := "A linked git worktree. It has uncommitted changes, commits not merged into the default branch, or its state could not be determined: removing it may lose work."
	if merged == "yes" && dirty == "no" && !w.locked {
		safety = suggest.Review
		why = "A linked git worktree whose HEAD is merged into the default branch and which has no uncommitted changes: probably finished work. Build outputs and dependencies inside are often large."
	}
	remove := "git -C " + suggest.ShellQuote(w.repo) + " worktree remove " + suggest.ShellQuote(w.path)
	cmds := []string{remove}
	how := remove
	if dirty != "no" {
		how += "   (refuses with uncommitted changes; --force discards them: commit or stash first)"
	}
	if branch != "" && branch != "HEAD" {
		del := "git -C " + suggest.ShellQuote(w.repo) + " branch -d " + suggest.ShellQuote(branch)
		how += "; then optionally: " + del
		cmds = append(cmds, del)
	}
	shownBranch := branch
	switch branch {
	case "":
		shownBranch = "?"
	case "HEAD":
		shownBranch = "(detached)"
	}
	shownDirty := map[string]string{"no": "no", "unknown": "?"}[dirty]
	if dirty == "yes" {
		shownDirty = strconv.Itoa(len(lines(out))) + " files"
	}
	shownMerged := map[string]string{"yes": "yes", "no": "no", "unknown": "?"}[merged]
	s := suggest.Suggestion{
		ID: "git-worktrees:" + w.path, Title: "Git worktree " + base(w.path) + " (" + base(w.repo) + ")",
		Label:  base(w.path),
		Safety: safety, Why: why, How: how, Evidence: ev, Paths: []string{w.path}, Commands: cmds,
		Facts: []suggest.Fact{
			{Key: "repo", Value: base(w.repo)},
			{Key: "branch", Value: shownBranch},
			{Key: "merged", Value: shownMerged},
			{Key: "dirty", Value: shownDirty},
		},
	}
	s.ApplyMeasure(*w.measure)
	if s.Reclaimable != nil && *s.Reclaimable != s.Size {
		s.Evidence = append(s.Evidence, "reclaimable "+size.Format(*s.Reclaimable)+" of "+size.Format(s.Size))
	}
	return s
}

// defaultBranch returns origin/HEAD's target, else main or master.
func defaultBranch(git func(time.Duration, string, ...string) (string, error), repo string) string {
	if ref, err := git(gitTimeout, repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && ref != "" {
		return ref
	}
	for _, b := range []string{"main", "master"} {
		if _, err := git(gitTimeout, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err == nil {
			return b
		}
	}
	return ""
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}
