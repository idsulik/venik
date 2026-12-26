package rules

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/idsulik/venik/internal/suggest"
)

type unrealProject struct {
	id, dir, title, restore string
}

func (r unrealProject) ID() string    { return r.id }
func (r unrealProject) Title() string { return r.title }

func (r unrealProject) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	var out []suggest.Suggestion
	seen := map[string]bool{}
	add := func(path string) {
		if seen[path] || !isDir(path) {
			return
		}
		seen[path] = true
		s, ok := measured(env, suggest.Suggestion{
			ID: r.id + ":" + path, Title: r.title, Label: base(filepath.Dir(path)), Safety: suggest.Review,
			Why: r.restore,
			How: "Close Unreal Editor and stop builds. Check for custom files before removing only the listed directory.",
		}, path)
		if ok {
			out = append(out, s)
		}
	}
	if r.dir == "DerivedDataCache" && env.OS() == "darwin" {
		add(env.Path("~/Library/Application Support/Epic/UnrealEngine/Common/DerivedDataCache"))
	}
	var walk func(string, int)
	walk = func(dir string, depth int) {
		if ctxDone(ctx) || depth > staleMaxDepth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		// Only project-local output qualifies. Leave engine installations alone.
		for _, e := range entries {
			if filepath.Ext(e.Name()) == ".uproject" && e.Type().IsRegular() {
				add(filepath.Join(dir, r.dir))
				return
			}
		}
		for _, e := range entries {
			n := e.Name()
			if !e.IsDir() || strings.HasPrefix(n, ".") || dir == env.Home && homeSkip[n] {
				continue
			}
			switch n {
			case "node_modules", "Intermediate", "DerivedDataCache", "Binaries", "Saved", "Engine":
				continue
			}
			walk(filepath.Join(dir, n), depth+1)
		}
	}
	for _, root := range env.ProjectRoots {
		if isDir(root) {
			walk(root, 0)
		}
	}
	return out, ctx.Err()
}
