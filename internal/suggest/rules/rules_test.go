package rules

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/suggest"
	st "github.com/idsulik/venik/internal/suggest/suggesttest"
)

const day = 24 * time.Hour

func byID(ss []suggest.Suggestion) map[string]suggest.Suggestion {
	m := map[string]suggest.Suggestion{}
	for _, s := range ss {
		m[s.ID] = s
	}
	return m
}

func check(t *testing.T, r suggest.Rule, env *suggest.Env) map[string]suggest.Suggestion {
	t.Helper()
	got, err := r.Check(context.Background(), env)
	if err != nil {
		t.Fatalf("%s: %v", r.ID(), err)
	}
	return byID(got)
}

func TestAllRulesHaveUniqueIDsAndTitles(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range All() {
		if seen[r.ID()] {
			t.Errorf("duplicate id %s", r.ID())
		}
		seen[r.ID()] = true
		if tt, ok := r.(suggest.Titled); !ok || tt.Title() == "" {
			t.Errorf("%s has no title", r.ID())
		}
	}
	for _, d := range suggest.BuiltinRules() {
		if seen[d.ID()] {
			t.Errorf("builtin and code rule share id %s", d.ID())
		}
	}
}

func TestMissingToolsAreSilent(t *testing.T) {
	env := st.Env(t, &st.Runner{}) // every command "not found"
	for _, r := range All() {
		got, err := r.Check(context.Background(), env)
		if err != nil || len(got) != 0 {
			t.Errorf("%s on an empty system: %v, %+v", r.ID(), err, got)
		}
	}
}

func TestSimRuntimes(t *testing.T) {
	now := time.Now()
	ts := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	rts := map[string]any{
		"CUR":    map[string]any{"identifier": "CUR", "version": "27.2", "build": "b1", "platformIdentifier": "com.apple.platform.iphonesimulator", "sizeBytes": 8e9, "deletable": true},
		"NEVER":  map[string]any{"identifier": "NEVER", "version": "26.0", "build": "b2", "platformIdentifier": "com.apple.platform.iphonesimulator", "sizeBytes": 7e9, "deletable": true, "path": "/System/x"},
		"OLD":    map[string]any{"identifier": "OLD", "version": "10.0", "build": "b3", "platformIdentifier": "com.apple.platform.watchsimulator", "sizeBytes": 3e9, "deletable": true, "lastUsedAt": ts(100 * day)},
		"RECENT": map[string]any{"identifier": "RECENT", "version": "25.0", "build": "b4", "platformIdentifier": "com.apple.platform.iphonesimulator", "sizeBytes": 7e9, "deletable": true, "lastUsedAt": ts(5 * day)},
		"SYSTEM": map[string]any{"identifier": "SYSTEM", "version": "24.0", "build": "b5", "platformIdentifier": "com.apple.platform.iphonesimulator", "sizeBytes": 7e9, "deletable": false},
	}
	js, _ := json.Marshal(rts)
	r := &st.Runner{Script: map[string]st.Resp{
		"xcrun simctl runtime list -j": {Out: string(js)},
		"xcodebuild -showsdks":         {Out: "iOS Simulator SDKs:\n\tSimulator - iOS 27.2   \t-sdk iphonesimulator27.2\nwatchOS Simulator SDKs:\n\t-sdk watchsimulator11.2\n"},
	}}
	env := st.Env(t, r)
	got := check(t, SimRuntimes{}, env)
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	never, old := got["simulator-runtimes:NEVER"], got["simulator-runtimes:OLD"]
	if never.Safety != suggest.Safe || never.Evidence[0] != "never used per simctl" || never.How != "xcrun simctl runtime delete NEVER   (or Xcode > Settings > Components)" ||
		*never.Reclaimable != 7e9 || never.Paths[0] != "/System/x" || !strings.Contains(never.Title, "iOS 26.0") {
		t.Errorf("never = %+v", never)
	}
	if old.Safety != suggest.Review || !strings.Contains(old.Evidence[0], "100d ago") || !strings.Contains(old.Title, "watchOS") {
		t.Errorf("old = %+v", old)
	}
	env.MinSize = 5e9
	if got := check(t, SimRuntimes{}, env); len(got) != 1 {
		t.Errorf("min size: %v", got)
	}
}

func TestSimUnavailable(t *testing.T) {
	env := st.Env(t, nil)
	dev := filepath.Join(env.Home, "Library/Developer/CoreSimulator/Devices/UDID1")
	st.File(t, filepath.Join(dev, "data", "big"), 20000)
	js := `{"devices":{"rt":[{"name":"iPhone","udid":"UDID1","dataPath":"` + dev + `/data"}]}}`
	env.Run = &st.Runner{Script: map[string]st.Resp{"xcrun simctl list devices unavailable -j": {Out: js}}}
	got := check(t, SimUnavailable{}, env)
	s, ok := got["simulator-unavailable-devices"]
	if !ok || s.Paths[0] != dev || s.Size < 20000 || s.How != "xcrun simctl delete unavailable" {
		t.Errorf("got %+v", got)
	}
	env.Run = &st.Runner{Script: map[string]st.Resp{"xcrun simctl list devices unavailable -j": {Out: `{"devices":{"rt":[]}}`}}}
	if got := check(t, SimUnavailable{}, env); len(got) != 0 {
		t.Errorf("no devices: %v", got)
	}
}

func TestBrewOrphans(t *testing.T) {
	env := st.Env(t, nil)
	prefix := filepath.Join(env.Root, "opt", "homebrew")
	v := filepath.Join(prefix, "var")
	for _, p := range []string{"mysql/ibdata1", "postgresql@14/base", "redis/dump.rdb", "foo/data", "homebrew/locks/x", "lib/dbus/x", "db/net-snmp/x", "db/gone-tool/x"} {
		st.File(t, filepath.Join(v, p), 5000)
	}
	st.File(t, filepath.Join(v, "log", "php-fpm.log"), 5000)
	st.File(t, filepath.Join(v, "log", "old-daemon.log"), 5000)
	env.Run = &st.Runner{Script: map[string]st.Resp{
		"brew --prefix":          {Out: prefix + "\n"},
		"brew list --formula -1": {Out: "postgresql@14\nphp\ndbus\nnet-snmp\ngit\n"},
	}}
	got := check(t, BrewOrphans{}, env)
	want := map[string]string{
		"homebrew-orphan-data:mysql":              suggest.Risky,
		"homebrew-orphan-data:redis":              suggest.Risky,
		"homebrew-orphan-data:foo":                suggest.Review,
		"homebrew-orphan-data:db/gone-tool":       suggest.Review,
		"homebrew-orphan-data:log/old-daemon.log": suggest.Review,
	}
	if len(got) != len(want) {
		t.Errorf("got %d: %v", len(got), keys(got))
	}
	for id, safety := range want {
		s, ok := got[id]
		if !ok || s.Safety != safety {
			t.Errorf("%s: %+v", id, s)
			continue
		}
		if !strings.HasPrefix(s.How, "rm -rf ") || !strings.Contains(s.Evidence[0], "brew list --formula") {
			t.Errorf("%s: %+v", id, s)
		}
	}
	// brew list failing: be conservative
	env.Run = &st.Runner{Script: map[string]st.Resp{"brew --prefix": {Out: prefix}, "brew list --formula -1": {Err: errors.New("x")}}}
	if got := check(t, BrewOrphans{}, env); len(got) != 0 {
		t.Errorf("brew list failed: %v", keys(got))
	}
}

func keys(m map[string]suggest.Suggestion) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestOwned(t *testing.T) {
	f := []string{"mysql@8.4", "postgresql@16", "php", "mongodb-community", "redis"}
	for _, n := range []string{"mysql", "postgres", "postgresql@16", "php-fpm", "mongodb", "redis", "redis-sentinel"} {
		if !owned(dataName(n), f) {
			t.Errorf("%s should be owned", n)
		}
	}
	for _, n := range []string{"postgresql@14", "elasticsearch", "mariadb", "foo"} {
		if owned(dataName(n), f) {
			t.Errorf("%s should be orphaned", n)
		}
	}
}

func TestAppLeftovers(t *testing.T) {
	r := &st.Runner{Script: map[string]st.Resp{
		"brew list -1": {Out: "ffmpeg\n"},
		"mdfind kMDItemCFBundleIdentifier == 'com.spotlight.knows'": {Out: "/Volumes/X/Knows.app\n"},
	}}
	env := st.Env(t, r)
	env.LookPath = func(n string) bool { return n == "swift" || n == "mytool" }
	lib := filepath.Join(env.Home, "Library")
	for _, p := range []string{
		"Containers/com.gone.app/Data/f", "Containers/com.kept.app.extension/Data/f", "Containers/com.apple.mail/f",
		"Containers/not-a-bundle/f", "Containers/com.spotlight.knows/f",
		"Caches/com.gone.other/f", "Caches/com.kept.app/f", "Caches/org.swift.swiftpm/f", "Caches/plainname/f",
		"Application Support/GoneApp/f", "Application Support/Kept/f", "Application Support/AddressBook/f",
		"Application Support/ffmpeg/f", "Application Support/mytool/f", "Application Support/Wispr/f",
		"Application Support/com.electron.wispr-flow/f",
		"Saved Application State/com.gone.app.savedState/f", "Group Containers/ABCDE12345.com.gone.group/f",
		"Group Containers/group.com.kept.app/f", "HTTPStorages/com.apple.Safari/f",
		"Application Support/Kiro/f", "Caches/dev.kiro.desktop/f", "WebKit/dev.kiro.desktop/f",
		"HTTPStorages/com.busy.tool/f",
	} {
		st.File(t, filepath.Join(lib, p), 3000)
	}
	st.Age(t, lib, 365*24*time.Hour)
	st.File(t, filepath.Join(lib, "HTTPStorages/com.busy.tool/new"), 10) // still written to: skipped
	rule := &AppLeftovers{Apps: func(context.Context, *suggest.Env) []App {
		return []App{{Path: "/Applications/Kept.app", BundleID: "com.kept.app", Name: "Kept"},
			{Path: "/Applications/Wispr Flow.app", BundleID: "com.wispr.flow", Name: "Wispr Flow"}}
	}}
	got := check(t, rule, env)
	want := map[string]string{ // id -> places
		"app-leftovers:com.gone.app":   "Containers, Saved State",
		"app-leftovers:com.gone.other": "Caches",
		"app-leftovers:goneapp":        "App Support",
		"app-leftovers:com.gone.group": "Group Containers",
		"app-leftovers:kiro":           "App Support, Caches, WebKit",
	}
	if len(got) != len(want) {
		t.Errorf("got %v", keys(got))
	}
	for id, places := range want {
		s, ok := got[id]
		if !ok || s.Safety != suggest.Review || !strings.HasPrefix(s.How, "rm -rf ") || len(s.Commands) != len(s.Paths) {
			t.Errorf("%s: %+v", id, s)
			continue
		}
		if len(s.Facts) != 1 || s.Facts[0].Value != places {
			t.Errorf("%s places: %+v", id, s.Facts)
		}
	}
	if s := got["app-leftovers:kiro"]; s.Label != "Kiro" || len(s.Paths) != 3 || s.Size != 3*got["app-leftovers:goneapp"].Size {
		t.Errorf("kiro group: %+v", s)
	}
	// no app list at all: nothing (everything would look orphaned)
	empty := &AppLeftovers{Apps: func(context.Context, *suggest.Env) []App { return nil }}
	if got := check(t, empty, env); len(got) != 0 {
		t.Errorf("no apps: %v", keys(got))
	}
}

func TestInstalledApps(t *testing.T) {
	env := st.Env(t, nil)
	app := filepath.Join(env.Root, "Applications", "Foo.app")
	st.File(t, filepath.Join(app, "Contents", "Info.plist"), 10)
	st.File(t, filepath.Join(env.Root, "Applications", "Vendor Suite", "Bar.app", "Contents", "Info.plist"), 10)
	env.Run = &st.Runner{Script: map[string]st.Resp{
		"plutil -convert json -o - " + filepath.Join(app, "Contents/Info.plist"): {Out: `{"CFBundleIdentifier":"com.foo","CFBundleName":"Foo Pro","CFBundleExecutable":"foo"}`},
	}}
	apps := InstalledApps(context.Background(), env)
	var ids, names []string
	for _, a := range apps {
		ids = append(ids, a.BundleID)
		names = append(names, a.Name)
	}
	j := strings.Join(names, ",")
	if !strings.Contains(strings.Join(ids, ","), "com.foo") || !strings.Contains(j, "Vendor Suite") || !strings.Contains(j, "Bar") {
		t.Errorf("apps = %+v", apps)
	}
}

func TestProjectDeps(t *testing.T) {
	env := st.Env(t, nil)
	root := filepath.Join(env.Home, "Development")
	env.ProjectRoots = []string{root}
	mk := func(p string, n int) { st.File(t, filepath.Join(root, p), n) }
	mk("old/package.json", 10)
	mk("old/node_modules/x/index.js", 9000)
	mk("old/.next/cache/x", 9000)
	mk("rusty/Cargo.toml", 10)
	mk("rusty/target/debug/bin", 9000)
	mk("notrust/target/x", 9000) // no Cargo.toml: not a build dir
	mk("py/main.py", 10)
	mk("py/.venv/pyvenv.cfg", 10)
	mk("py/.venv/lib/x", 9000)
	mk("py/venv/lib/x", 9000) // no pyvenv.cfg
	mk("fresh/package.json", 10)
	mk("fresh/node_modules/x", 9000)
	mk("deep/a/b/proj/package.json", 10)
	mk("deep/a/b/proj/node_modules/x", 9000)
	for _, p := range []string{"old", "rusty", "notrust", "py", "deep"} {
		st.Age(t, filepath.Join(root, p), 200*day)
	}
	// a fresh file inside node_modules must not make the project look active
	mk("old/node_modules/x/new.js", 10)
	mk("idle/package.json", 10)
	mk("idle/node_modules/x", 9000)
	st.Age(t, filepath.Join(root, "idle"), 30*day)
	got := check(t, ProjectDeps{}, env)
	want := map[string]struct{ safety, status string }{
		filepath.Join(root, "old/node_modules"):           {suggest.Safe, "old 200d"},
		filepath.Join(root, "old/.next"):                  {suggest.Safe, "old 200d"},
		filepath.Join(root, "rusty/target"):               {suggest.Safe, "old 200d"},
		filepath.Join(root, "py/.venv"):                   {suggest.Review, "old 200d"}, // venvs are review at best
		filepath.Join(root, "deep/a/b/proj/node_modules"): {suggest.Safe, "old 200d"},
		filepath.Join(root, "idle/node_modules"):          {suggest.Review, "idle 30d"},
		filepath.Join(root, "fresh/node_modules"):         {suggest.Risky, "active"},
	}
	if len(got) != len(want) {
		t.Errorf("got %v", keys(got))
	}
	for p, w := range want {
		s, ok := got["project-dependencies:"+p]
		if !ok || s.Safety != w.safety {
			t.Errorf("%s: %+v", p, s)
			continue
		}
		var status string
		for _, f := range s.Facts {
			if f.Key == "project" {
				status = f.Value
			}
		}
		if !strings.HasPrefix(status, w.status) {
			t.Errorf("%s: status %q, want %q", p, status, w.status)
		}
	}

	// tiers come from the env (config)
	env.DepsFresh, env.DepsOld = 7*day, 20*day
	got = check(t, ProjectDeps{}, env)
	if s := got["project-dependencies:"+filepath.Join(root, "idle/node_modules")]; s.Safety != suggest.Safe {
		t.Errorf("idle with old=20d: %+v", s)
	}
}

func TestAndroid(t *testing.T) {
	env := st.Env(t, nil)
	st.File(t, filepath.Join(env.Home, ".android/avd/Pixel.avd/userdata.img"), 9000)
	st.File(t, filepath.Join(env.Home, ".android/avd/Pixel.ini"), 10)
	img := filepath.Join(env.Home, "Library/Android/sdk/system-images/android-34/google_apis/arm64-v8a")
	st.File(t, filepath.Join(img, "system.img"), 9000)
	st.Age(t, img, 40*day)
	got := check(t, Android{}, env)
	avd, ok1 := got["android-emulators:avd/Pixel"]
	si, ok2 := got["android-emulators:system-images;android-34;google_apis;arm64-v8a"]
	if !ok1 || !ok2 || len(got) != 2 {
		t.Fatalf("got %v", keys(got))
	}
	if !strings.Contains(avd.How, "avdmanager delete avd -n Pixel") || si.How != "sdkmanager --uninstall 'system-images;android-34;google_apis;arm64-v8a'   (or Android Studio > SDK Manager)" ||
		!strings.Contains(si.Evidence[0], "40d") {
		t.Errorf("avd=%+v\nimg=%+v", avd, si)
	}
}

func TestCodeSignClones(t *testing.T) {
	env := st.Env(t, nil)
	// Exercise the private-size evidence independently of the test host filesystem.
	env.Measure = func(p string) (suggest.Measure, error) {
		m, err := suggest.ScanMeasure(p)
		m.ReclaimKnown, m.Reclaimable = true, m.Size
		return m, err
	}
	folders := filepath.Join(env.Root, "var", "folders", "ab", "cd")
	st.File(t, filepath.Join(folders, "X", "com.foo.code_sign_clone", "code_sign_clone.abc", "Foo.app", "bin"), 9000)
	st.File(t, filepath.Join(folders, "X", "unrelated", "f"), 9000)
	if err := os.MkdirAll(filepath.Join(folders, "T"), 0o755); err != nil {
		t.Fatal(err)
	}
	st.SetVar(env, "TMPDIR", filepath.Join(folders, "T")+"/")
	got := check(t, CodeSignClones{}, env)
	s, ok := got["code-sign-clones:com.foo.code_sign_clone"]
	if !ok || len(got) != 1 || s.Reclaimable == nil || !strings.Contains(s.Evidence[0], "reclaimable") {
		t.Errorf("got %+v", got)
	}
}

func TestDockerRule(t *testing.T) {
	df := `{"Active":"2","Reclaimable":"1.2GB (45%)","Size":"2.6GB","TotalCount":"10","Type":"Images"}
{"Active":"0","Reclaimable":"3.1GB","Size":"3.1GB","TotalCount":"42","Type":"Build Cache"}
{"Active":"0","Reclaimable":"512MB (100%)","Size":"512MB","TotalCount":"1","Type":"Local Volumes"}
{"Active":"1","Reclaimable":"0B (0%)","Size":"1kB","TotalCount":"1","Type":"Containers"}`
	env := st.Env(t, &st.Runner{Script: map[string]st.Resp{"docker system df --format {{json .}}": {Out: df}}})
	raw := filepath.Join(env.Home, "Library/Containers/com.docker.docker/Data/vms/0/data/Docker.raw")
	st.File(t, raw, 20000)
	got := check(t, Docker{}, env)
	if len(got) != 4 { // containers have nothing reclaimable
		t.Fatalf("got %v", keys(got))
	}
	if s := got["docker:build-cache"]; s.Safety != suggest.Safe || s.How != "docker builder prune" || *s.Reclaimable != 3.1e9 {
		t.Errorf("build cache = %+v", s)
	}
	if s := got["docker:local-volumes"]; s.Safety != suggest.Risky {
		t.Errorf("volumes = %+v", s)
	}
	if s := got["docker:disk-image"]; s.Safety != suggest.Risky || s.Reclaimable != nil || len(s.Evidence) != 1 {
		t.Errorf("disk image = %+v", s)
	}
	env.Run = &st.Runner{Script: map[string]st.Resp{"docker system df --format {{json .}}": {Err: errors.New("daemon down")}}}
	got = check(t, Docker{}, env)
	if s := got["docker:disk-image"]; len(got) != 1 || len(s.Evidence) != 2 || !strings.Contains(s.Evidence[1], "not reachable") {
		t.Errorf("daemon down: %+v", got)
	}
}

func TestWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@example.com")
	}
	env := st.Env(t, suggest.ExecRunner{Timeout: 10 * time.Second})
	base := filepath.Join(env.Home, "wt")
	repo := filepath.Join(base, "repo")
	git := func(dir string, args ...string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(base, "init", "-q", "-b", "main", repo)
	st.File(t, filepath.Join(repo, "README"), 10)
	git(repo, "add", ".")
	git(repo, "commit", "-q", "-m", "init")
	for _, n := range []string{"clean", "dirty", "unmerged", "gone"} {
		git(repo, "worktree", "add", "-q", filepath.Join(base, n), "-b", n)
	}
	st.File(t, filepath.Join(base, "dirty", "untracked.bin"), 9000)
	st.File(t, filepath.Join(base, "unmerged", "work.txt"), 9000)
	git(filepath.Join(base, "unmerged"), "add", ".")
	git(filepath.Join(base, "unmerged"), "commit", "-q", "-m", "work")
	if err := os.RemoveAll(filepath.Join(base, "gone")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(env.Home, "elsewhere")
	git(repo, "worktree", "add", "-q", outside, "-b", "outside")

	env.WorktreeRoots = []string{base}
	got := check(t, Worktrees{}, env)
	clean, dirty, unmerged, out := got["git-worktrees:"+filepath.Join(base, "clean")], got["git-worktrees:"+filepath.Join(base, "dirty")],
		got["git-worktrees:"+filepath.Join(base, "unmerged")], got["git-worktrees:"+outside]
	prune := got["git-worktrees:prune:"+repo]
	if clean.Safety != suggest.Review || !hasEv(clean, "merged into main: yes") || !hasEv(clean, "dirty: no") || !hasEv(clean, "branch clean") {
		t.Errorf("clean = %+v", clean)
	}
	if !strings.HasPrefix(clean.How, "git -C "+repo+" worktree remove "+filepath.Join(base, "clean")) || !strings.Contains(clean.How, "branch -d clean") {
		t.Errorf("clean how = %q", clean.How)
	}
	if dirty.Safety != suggest.Risky || !hasEv(dirty, "dirty: 1 changed/untracked files") || !strings.Contains(dirty.How, "--force") {
		t.Errorf("dirty = %+v", dirty)
	}
	if unmerged.Safety != suggest.Risky || !hasEv(unmerged, "merged into main: no") {
		t.Errorf("unmerged = %+v", unmerged)
	}
	if out.Safety != suggest.Review || len(out.Paths) != 1 { // found via repo metadata, outside the roots
		t.Errorf("outside = %+v", out)
	}
	if prune.Safety != suggest.Safe || prune.How != "git -C "+repo+" worktree prune" || !hasEv(prune, "gone (") {
		t.Errorf("prune = %+v", prune)
	}
	if len(got) != 5 {
		t.Errorf("got %v", keys(got))
	}
}

func hasEv(s suggest.Suggestion, sub string) bool {
	for _, e := range s.Evidence {
		if strings.Contains(e, sub) {
			return true
		}
	}
	return false
}

func TestProjectDepsEcosystems(t *testing.T) {
	env := st.Env(t, nil)
	root := filepath.Join(env.Home, "Development")
	env.ProjectRoots = []string{root}
	mk := func(p string, n int) { st.File(t, filepath.Join(root, p), n) }
	mk("php/composer.json", 10)
	mk("php/vendor/laravel/x.php", 9000)
	mk("goproj/go.mod", 10)
	mk("goproj/vendor/github.com/x/x.go", 9000) // Go vendor is source: not a candidate
	mk("ios/Podfile", 10)
	mk("ios/Pods/Alamofire/x", 9000)
	mk("pn/package.json", 10)
	mk("pn/pnpm-lock.yaml", 10)
	mk("pn/node_modules/x", 9000)
	mk("flutter/pubspec.yaml", 10)
	mk("flutter/.dart_tool/x", 9000)
	mk("droid/settings.gradle", 10)
	mk("droid/.gradle/8.0/x", 9000)
	for _, p := range []string{"php", "goproj", "ios", "pn", "flutter", "droid"} {
		st.Age(t, filepath.Join(root, p), 200*day)
	}
	got := check(t, ProjectDeps{}, env)
	want := map[string]string{
		"php/vendor":         "composer install",
		"ios/Pods":           "pod install",
		"pn/node_modules":    "pnpm install",
		"flutter/.dart_tool": "flutter pub get (or dart pub get)",
		"droid/.gradle":      "./gradlew build",
	}
	if len(got) != len(want) {
		t.Errorf("got %v", keys(got))
	}
	for p, restore := range want {
		s, ok := got["project-dependencies:"+filepath.Join(root, p)]
		if !ok {
			t.Errorf("%s missing", p)
			continue
		}
		var fact string
		for _, f := range s.Facts {
			if f.Key == "restore" {
				fact = f.Value
			}
		}
		if fact != restore || !strings.Contains(s.How, restore) || len(s.Commands) != 1 || !strings.HasPrefix(s.Commands[0], "rm -rf ") {
			t.Errorf("%s: restore %q, how %q, commands %v", p, fact, s.How, s.Commands)
		}
	}
}

func TestProjectDepsSmallFolded(t *testing.T) {
	old := smallDepMin
	smallDepMin = 100
	t.Cleanup(func() { smallDepMin = old })
	env := st.Env(t, nil)
	root := filepath.Join(env.Home, "Development")
	env.ProjectRoots = []string{root}
	env.MinSize = 20000
	for _, p := range []string{"a", "b", "c"} {
		st.File(t, filepath.Join(root, p, "package.json"), 10)
		st.File(t, filepath.Join(root, p, "node_modules", "x"), 9000)
		st.Age(t, filepath.Join(root, p), 200*day)
	}
	st.File(t, filepath.Join(root, "big", "composer.json"), 10)
	st.File(t, filepath.Join(root, "big", "vendor", "x"), 30000)
	st.Age(t, filepath.Join(root, "big"), 200*day)
	got := check(t, ProjectDeps{}, env)
	if _, ok := got["project-dependencies:"+filepath.Join(root, "big", "vendor")]; !ok {
		t.Errorf("big vendor missing: %v", keys(got))
	}
	s, ok := got["project-dependencies:smaller:old"]
	if !ok || len(s.Paths) != 3 || len(s.Commands) != 3 || s.Safety != suggest.Safe || s.Size < 27000 {
		t.Fatalf("smaller: %+v (all %v)", s, keys(got))
	}
}
