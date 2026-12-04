package rules

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
)

// CodeSignClones reports macOS code_sign_clone dirs in the per-user X
// folder ($TMPDIR/../X). They are APFS clones of app bundles: big on paper,
// but deleting them usually frees only their reclaimable part.
type CodeSignClones struct{}

// ID implements suggest.Rule.
func (CodeSignClones) ID() string { return "code-sign-clones" }

// Title implements suggest.Titled.
func (CodeSignClones) Title() string { return "macOS code_sign_clone copies of apps" }

// Check implements suggest.Rule.
func (CodeSignClones) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	tmp := env.Getenv("TMPDIR")
	if tmp == "" {
		return nil, nil
	}
	if r, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = r
	}
	xdir := filepath.Join(filepath.Dir(filepath.Clean(tmp)), "X")
	matches, _ := filepath.Glob(filepath.Join(xdir, "*code_sign_clone*"))
	var res []suggest.Suggestion
	for _, p := range matches {
		if ctxDone(ctx) {
			return res, ctx.Err()
		}
		s := suggest.Suggestion{
			ID: "code-sign-clones:" + base(p), Title: "Code-signing clone of an app: " + base(p), Label: strings.TrimSuffix(base(p), ".code_sign_clone"), Safety: suggest.Review,
			Why: "macOS keeps APFS clones of app bundles here while verifying or updating them. Clones share blocks with the installed app, " +
				"so the size overstates what deleting frees: see reclaimable. Clones of old app versions own their blocks.",
			How: "quit the app and reboot (macOS cleans this folder), or rm -rf " + suggest.ShellQuote(p) + " while the app is not running",
		}
		if s, ok := measured(env, s, p); ok {
			if s.Reclaimable != nil {
				s.Evidence = []string{"reclaimable " + size.Format(*s.Reclaimable) + " of " + size.Format(s.Size) + " (APFS private size)"}
			}
			res = append(res, s)
		}
	}
	return res, nil
}
