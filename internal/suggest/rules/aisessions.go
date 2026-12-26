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
// Code, Codex). Only JSONL and Zstandard transcripts older than env.SessionsOlder are
// counted; memory, settings and recent sessions are never touched.
type AISessions struct{}

// ID implements suggest.Rule.
func (AISessions) ID() string { return "ai-cli-sessions" }

// Title implements suggest.Titled.
func (AISessions) Title() string { return "Old session history of AI coding CLIs" }

// DefaultSessionsOlder is the default age of reported transcripts.
const DefaultSessionsOlder = 30 * 24 * time.Hour

var aiSessionDirs = []struct{ name, dir, agent string }{
	{"Claude Code", "~/.claude/projects", "claude"},
	{"Codex", "~/.codex/sessions", "codex"},
}

// Check implements suggest.Rule.
func (AISessions) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	older := env.SessionsOlder
	if older <= 0 {
		older = DefaultSessionsOlder
	}
	cutoff := env.Now().Add(-older)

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
			if d.IsDir() || (!strings.HasSuffix(d.Name(), ".jsonl") && !strings.HasSuffix(d.Name(), ".jsonl.zst")) {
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
		cmd := fmt.Sprintf("venik %s analyze --older-than %s --sessions %s", c.agent, older, suggest.ShellQuote(root))
		s := suggest.Suggestion{
			ID: "ai-cli-sessions:" + strings.ToLower(strings.ReplaceAll(c.name, " ", "-")), Label: c.name,
			Title: c.name + " sessions older than " + suggest.Age(older), Safety: suggest.Review,
			Paths: []string{root}, Size: total, Reclaimable: &total,
			NewestMtime: scan.UnixTime(newest.Unix()),
			Facts:       []suggest.Fact{{Key: "what", Value: fmt.Sprintf("%d transcripts older than %s", files, suggest.Age(older))}},
			Why:         "This is the full size of old transcripts including text and images. Deleting transcripts can break session history and resume.",
			How:         "Preview embedded image savings with " + cmd + ". Close the client and verify backups before using strip-images --apply.",
			Commands:    []string{cmd},
			Evidence:    []string{fmt.Sprintf("%d .jsonl or .jsonl.zst files under %s not modified for %s+", files, root, suggest.Age(older))},
		}
		res = append(res, s)
	}
	return res, nil
}
