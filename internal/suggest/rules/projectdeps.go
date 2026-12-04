package rules

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
)

// ProjectDeps finds dependency and build directories that one install/build
// command recreates (node_modules, composer vendor, Pods, .venv, target,
// framework caches, ...) inside projects under env.ProjectRoots, and tiers
// them by how long the project was untouched (dependency dirs themselves
// are ignored when judging the project's age): old projects are safe,
// idle ones need a look, active ones are listed as risky only so they stay
// visible without counting toward the total. A dir counts only next to its
// project manifest, so a committed vendor/ of another ecosystem is not hit.
type ProjectDeps struct{}

// ID implements suggest.Rule.
func (ProjectDeps) ID() string { return "project-dependencies" }

// Title implements suggest.Titled.
func (ProjectDeps) Title() string { return "Project dependency/build dirs" }

// Default project-age tiers.
const (
	DefaultDepsFresh = 14 * 24 * time.Hour
	DefaultDepsOld   = 60 * 24 * time.Hour
)

type depTier struct {
	name, safety, why string
}

func tierFor(age, fresh, old time.Duration) depTier {
	switch {
	case age >= old:
		return depTier{"old", suggest.Safe, "Dependencies or build output of projects untouched for a long time; one install/build command in the project recreates them when needed."}
	case age >= fresh:
		return depTier{"idle", suggest.Review, "Dependencies or build output of projects untouched for a while; delete if you are not coming back soon (one install/build command recreates them)."}
	default:
		return depTier{"active", suggest.Risky, "Dependencies or build output of projects you are working on: listed so you see the space, not counted in the total. Deleting only costs a reinstall."}
	}
}

// stricter returns the more cautious of two safety levels.
func stricter(a, b string) string {
	rank := map[string]int{suggest.Safe: 0, suggest.Review: 1, suggest.Risky: 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

const staleMaxDepth = 8

// smallDepMin is the floor for dirs folded into the "smaller dirs" summary:
// below the global --min-size one by one, but many projects add up.
var smallDepMin int64 = 5 << 20

type depKind struct {
	safety  string
	markers []string // the project dir must contain one of these (empty: any)
	inside  string   // or the dep dir must contain this file
	// restore returns the command that recreates the dir, given the
	// project's file names (to pick npm/pnpm/yarn/bun by lockfile).
	restore func(siblings map[string]bool) string
}

func fixed(cmd string) func(map[string]bool) string {
	return func(map[string]bool) string { return cmd }
}

// jsInstall picks the package manager by lockfile.
func jsInstall(s map[string]bool) string {
	switch {
	case s["pnpm-lock.yaml"]:
		return "pnpm install"
	case s["yarn.lock"]:
		return "yarn install"
	case s["bun.lockb"], s["bun.lock"]:
		return "bun install"
	default:
		return "npm install"
	}
}

func jsBuild(s map[string]bool) string {
	return strings.TrimSuffix(jsInstall(s), " install") + " run build"
}

var gradle = []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"}

var depKinds = map[string]depKind{
	// JavaScript / TypeScript
	"node_modules":     {suggest.Safe, []string{"package.json"}, "", jsInstall},
	"bower_components": {suggest.Safe, []string{"bower.json"}, "", fixed("bower install")},
	".next":            {suggest.Safe, []string{"package.json"}, "", fixed("next build (or next dev)")},
	".nuxt":            {suggest.Safe, []string{"package.json"}, "", fixed("nuxt build (or nuxt dev)")},
	".svelte-kit":      {suggest.Safe, []string{"package.json"}, "", fixed("vite build / svelte-kit sync")},
	".turbo":           {suggest.Safe, []string{"package.json", "turbo.json"}, "", jsBuild},
	".parcel-cache":    {suggest.Safe, []string{"package.json"}, "", jsBuild},
	".angular":         {suggest.Safe, []string{"angular.json"}, "", fixed("ng build")},
	// PHP
	"vendor": {suggest.Safe, []string{"composer.json"}, "", fixed("composer install")},
	// iOS / macOS
	"Pods": {suggest.Safe, []string{"Podfile"}, "", fixed("pod install")},
	// Dart / Flutter
	".dart_tool": {suggest.Safe, []string{"pubspec.yaml"}, "", fixed("flutter pub get (or dart pub get)")},
	// Rust, Zig
	"target":     {suggest.Safe, []string{"Cargo.toml"}, "", fixed("cargo build")},
	".zig-cache": {suggest.Safe, []string{"build.zig"}, "", fixed("zig build")},
	"zig-cache":  {suggest.Safe, []string{"build.zig"}, "", fixed("zig build")},
	// JVM / Android
	".gradle": {suggest.Safe, gradle, "", fixed("./gradlew build")},
	// Python
	".venv": {suggest.Review, nil, "pyvenv.cfg", fixed("uv sync (or python -m venv .venv && pip install -r requirements.txt)")},
	"venv":  {suggest.Review, nil, "pyvenv.cfg", fixed("uv sync (or python -m venv venv && pip install -r requirements.txt)")},
	".tox":  {suggest.Safe, []string{"tox.ini", "pyproject.toml"}, "", fixed("tox")},
	".nox":  {suggest.Safe, []string{"noxfile.py"}, "", fixed("nox")},
	// Elixir, Haskell, Elm
	"deps":        {suggest.Safe, []string{"mix.exs"}, "", fixed("mix deps.get")},
	"_build":      {suggest.Safe, []string{"mix.exs"}, "", fixed("mix compile")},
	".stack-work": {suggest.Safe, []string{"stack.yaml"}, "", fixed("stack build")},
	"elm-stuff":   {suggest.Safe, []string{"elm.json"}, "", fixed("elm make")},
	// Generic build output: may hold artifacts someone wants, so review.
	"build": {suggest.Review, append([]string{"CMakeLists.txt", "package.json", "pyproject.toml", "setup.py", "pubspec.yaml"}, gradle...), "", fixed("the project's build")},
}

// homeSkip are top-level home dirs that never hold projects.
var homeSkip = map[string]bool{"Library": true, "Pictures": true, "Music": true, "Movies": true, "Applications": true, ".Trash": true}

type depDir struct {
	path, project, kind string
	restore             string
	newest              time.Time // project's newest mtime, set after its walk
}

// Check implements suggest.Rule.
func (ProjectDeps) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	var found []*depDir
	for _, root := range env.ProjectRoots {
		if !isDir(root) {
			continue
		}
		walkProjects(ctx, env, root, 0, &found)
	}
	fresh, old := env.DepsFresh, env.DepsOld
	if fresh <= 0 {
		fresh = DefaultDepsFresh
	}
	if old <= 0 {
		old = DefaultDepsOld
	}
	now := env.Now()
	var res []suggest.Suggestion
	// Dirs below --min-size are folded per tier into one "smaller dirs" item.
	small := map[string]*suggest.Suggestion{}
	var tiers []string
	for _, d := range found {
		if ctxDone(ctx) {
			return res, ctx.Err()
		}
		if d.newest.IsZero() {
			continue
		}
		age := now.Sub(d.newest)
		tier := tierFor(age, fresh, old)
		k := depKinds[d.kind]
		safety := stricter(k.safety, tier.safety)
		rm := "rm -rf " + suggest.ShellQuote(d.path)
		status := tier.name + " " + daysAgo(now, d.newest)
		m, err := env.Measure(d.path)
		// Thresholds use what deleting frees: a pnpm node_modules is mostly
		// hard links into the store and frees next to nothing.
		free := m.Size
		if m.ReclaimKnown {
			free = m.Reclaimable
		}
		switch {
		case err != nil || free == 0:
		case free >= env.MinSize:
			s := suggest.Suggestion{
				ID: "project-dependencies:" + d.path, Title: d.kind + " of " + base(d.project) + " (" + tier.name + " project)",
				Label:    base(d.project),
				Safety:   safety,
				Why:      tier.why,
				How:      rm + "   (restore later: cd " + suggest.ShellQuote(d.project) + " && " + d.restore + ")",
				Commands: []string{rm},
				Facts: []suggest.Fact{
					{Key: "dir", Value: d.kind},
					{Key: "project", Value: status},
					{Key: "restore", Value: d.restore},
				},
				Evidence: []string{fmt.Sprintf("project %s not modified for %s (dependency dirs ignored)", d.project, daysAgo(now, d.newest))},
				Paths:    []string{d.path},
			}
			s.ApplyMeasure(m)
			res = append(res, s)
		case free >= smallDepMin:
			key := tier.name
			agg, ok := small[key]
			if !ok {
				agg = &suggest.Suggestion{
					ID: "project-dependencies:smaller:" + tier.name, Title: "Smaller dependency/build dirs of " + tier.name + " projects",
					Label: "smaller dirs", Safety: tier.safety, Paths: []string{}, Why: tier.why,
				}
				small[key] = agg
				tiers = append(tiers, key)
			}
			agg.Safety = stricter(agg.Safety, safety)
			agg.Paths = append(agg.Paths, d.path)
			agg.Commands = append(agg.Commands, rm)
			agg.Evidence = append(agg.Evidence, fmt.Sprintf("%s: %s, restore: %s", d.path, status, d.restore))
			agg.AddMeasure(m)
		}
	}
	for _, key := range tiers {
		agg := small[key]
		if len(agg.Paths) < 2 || agg.Effective() < env.MinSize {
			continue
		}
		agg.How = "rm -rf each path (restore per project with its install/build command; listed in evidence)"
		agg.Facts = []suggest.Fact{{Key: "dir", Value: fmt.Sprintf("%d dirs", len(agg.Paths))}, {Key: "project", Value: key}}
		agg.Evidence = append([]string{fmt.Sprintf("%d dirs between %s and --min-size", len(agg.Paths), size.Format(smallDepMin))}, agg.Evidence...)
		res = append(res, *agg)
	}
	return res, nil
}

// walkProjects returns the newest mtime under dir (dependency dirs, .git and
// other hidden dirs excluded) and records dependency dirs.
func walkProjects(ctx context.Context, env *suggest.Env, dir string, depth int, found *[]*depDir) time.Time {
	var newest time.Time
	if ctxDone(ctx) || depth > staleMaxDepth {
		return newest
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return newest
	}
	names := map[string]bool{}
	for _, e := range ents {
		names[e.Name()] = true
	}
	var mine []*depDir
	for _, e := range ents {
		n := e.Name()
		p := filepath.Join(dir, n)
		if e.IsDir() {
			if k, ok := depKinds[n]; ok && qualifies(k, names, p) {
				d := &depDir{path: p, project: dir, kind: n, restore: k.restore(names)}
				mine = append(mine, d)
				*found = append(*found, d)
				continue
			}
			if strings.HasPrefix(n, ".") || depth == 0 && dir == env.Home && homeSkip[n] {
				continue
			}
			if t := walkProjects(ctx, env, p, depth+1, found); t.After(newest) {
				newest = t
			}
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	for _, d := range mine {
		d.newest = newest
	}
	return newest
}

func qualifies(k depKind, siblings map[string]bool, p string) bool {
	if k.inside != "" {
		_, err := os.Lstat(filepath.Join(p, k.inside))
		return err == nil
	}
	for _, m := range k.markers {
		if siblings[m] {
			return true
		}
	}
	return len(k.markers) == 0
}
