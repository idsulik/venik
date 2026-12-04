package rules

import (
	"context"
	"path/filepath"

	"github.com/idsulik/venik/internal/suggest"
)

// ClaudeDesktop covers the Claude desktop app: the virtual machine image
// used for code execution (vm_bundles) and its HTTP cache.
type ClaudeDesktop struct{}

// ID implements suggest.Rule.
func (ClaudeDesktop) ID() string { return "claude-desktop" }

// Title implements suggest.Titled.
func (ClaudeDesktop) Title() string { return "Claude desktop app data" }

// Check implements suggest.Rule.
func (ClaudeDesktop) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	dir := env.Path("~/Library/Application Support/Claude")
	if !isDir(dir) {
		return nil, nil
	}
	var res []suggest.Suggestion
	vm := filepath.Join(dir, "vm_bundles")
	if s, ok := measured(env, suggest.Suggestion{
		ID: "claude-desktop:vm-bundles", Label: "vm_bundles", Title: "Claude desktop virtual machine image", Safety: suggest.Review,
		Facts: []suggest.Fact{{Key: "what", Value: "VM image for code execution"}},
		Why: "Disk images of the Linux virtual machine the Claude app uses to run code and work with files. " +
			"The app downloads it again (about 10 GB) the next time that feature is used.",
		How:      "quit Claude, then rm -rf " + suggest.ShellQuote(vm) + " (if you rarely use code execution in the desktop app)",
		Commands: []string{"rm -rf " + suggest.ShellQuote(vm)},
	}, vm); ok {
		if s.NewestMtime != 0 {
			s.Evidence = []string{"last used " + daysAgo(env.Now(), s.NewestMtime.Time()) + " ago"}
		}
		res = append(res, s)
	}
	if ctxDone(ctx) {
		return res, ctx.Err()
	}
	cache := filepath.Join(dir, "Cache", "Cache_Data")
	if s, ok := measured(env, suggest.Suggestion{
		ID: "claude-desktop:cache", Label: "Cache_Data", Title: "Claude desktop HTTP cache", Safety: suggest.Safe,
		Facts:    []suggest.Fact{{Key: "what", Value: "HTTP cache"}},
		Why:      "Web cache of the Electron app; refilled as needed.",
		How:      "quit Claude, then rm -rf " + suggest.ShellQuote(cache),
		Commands: []string{"rm -rf " + suggest.ShellQuote(cache)},
	}, cache); ok {
		res = append(res, s)
	}
	return res, nil
}
