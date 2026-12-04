package rules

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/suggest"
)

// AISessions reports old session transcripts of AI coding CLIs (Claude
// Code, Codex). Only *.jsonl transcripts older than env.SessionsOlder are
// counted; memory, settings and recent sessions are never touched.
type AISessions struct{}

// ID implements suggest.Rule.
func (AISessions) ID() string { return "ai-cli-sessions" }

// Title implements suggest.Titled.
func (AISessions) Title() string { return "Old session history of AI coding CLIs" }

// DefaultSessionsOlder is the default age of reported transcripts.
const DefaultSessionsOlder = 30 * 24 * time.Hour

var aiSessionDirs = []struct{ name, dir, resume string }{
	{"Claude Code", "~/.claude/projects", "claude --resume"},
	{"Codex", "~/.codex/sessions", "codex resume"},
}

// Check implements suggest.Rule.
func (AISessions) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	older := env.SessionsOlder
	if older <= 0 {
		older = DefaultSessionsOlder
	}
	cutoff := env.Now().Add(-older)
	days := int(older.Hours() / 24)
	var res []suggest.Suggestion
	for _, c := range aiSessionDirs {
		root := env.Path(c.dir)
		if !isDir(root) {
			continue
		}
		var files, total int64
		var newest time.Time
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable: skip
			}
			if ctxDone(ctx) {
				return ctx.Err()
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			fi, err := d.Info()
			if err != nil || !fi.Mode().IsRegular() || !fi.ModTime().Before(cutoff) {
				return nil
			}
			files++
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				total += st.Blocks * 512
			} else {
				total += fi.Size()
			}
			if fi.ModTime().After(newest) {
				newest = fi.ModTime()
			}
			return nil
		})
		if err != nil {
			return res, err
		}
		if files == 0 || total < env.MinSize {
			continue
		}
		cmd := fmt.Sprintf("find %s -type f -name '*.jsonl' -mtime +%d -delete", suggest.ShellQuote(root), days)
		s := suggest.Suggestion{
			ID: "ai-cli-sessions:" + strings.ToLower(strings.ReplaceAll(c.name, " ", "-")), Label: c.name,
			Title: c.name + " sessions older than " + suggest.Age(older), Safety: suggest.Review,
			Paths: []string{root}, Size: total, Reclaimable: &total,
			NewestMtime: scan.UnixTime(newest.Unix()),
			Facts:       []suggest.Fact{{Key: "what", Value: fmt.Sprintf("%d transcripts older than %s", files, suggest.Age(older))}},
			Why: "Saved transcripts of past " + c.name + " sessions; they grow with every session and are never pruned. " +
				"Only *.jsonl files older than the threshold are counted; recent sessions, memory and settings stay.",
			How:      "run the command (deletes only those old transcripts); afterwards `" + c.resume + "` and history no longer show those sessions",
			Commands: []string{cmd},
			Evidence: []string{fmt.Sprintf("%d *.jsonl files under %s not modified for %s+", files, root, suggest.Age(older))},
		}
		if c.name == "Claude Code" {
			s.Commands = append(s.Commands, "find "+suggest.ShellQuote(root)+" -mindepth 2 -type d -empty -delete")
		}
		res = append(res, s)
	}
	return res, nil
}
