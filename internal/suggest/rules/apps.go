package rules

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
)

// AppLeftovers finds ~/Library entries (Application Support, Containers,
// Group Containers, Caches, HTTPStorages, WebKit, Saved Application State,
// Logs) that no installed app matches and nothing wrote to for 14 days, one
// suggestion per app. Matching is
// fuzzy, so results are always "review"; Apple and system entries are skipped.
type AppLeftovers struct {
	// Apps lists installed apps; nil uses InstalledApps. Tests inject fakes.
	Apps func(ctx context.Context, env *suggest.Env) []App
}

// App is an installed application bundle.
type App struct {
	Path, BundleID, Name, Executable string
}

// ID implements suggest.Rule.
func (*AppLeftovers) ID() string { return "app-leftovers" }

// Title implements suggest.Titled.
func (*AppLeftovers) Title() string { return "~/Library data of uninstalled apps" }

// appSupportSkip are Application Support entries owned by macOS itself or
// covered by other rules.
var appSupportSkip = map[string]bool{
	"addressbook": true, "callhistorydb": true, "callhistorytransactions": true, "clouddocs": true,
	"crashreporter": true, "diskimages": true, "dock": true, "fileprovider": true, "knowledge": true,
	"mobilesync": true, "syncservices": true, "icdd": true, "icloud": true, "networkserviceproxy": true,
	"caches": true, "applemediaservices": true, "animoji": true, "coreparsec": true,
	"differentialprivacy": true, "locationaccessstored": true, "accounts": true, "askpermission": true,
	"backgroundtaskmanagement": true, "cardkit": true, "contextstoreagent": true, "familycircle": true,
	"homeenergyd": true, "idsselfregistration": true, "mediaanalysisd": true, "quicklook": true,
	"siri": true, "transparencyd": true, "videoconference": true, "virtualization": true,
}

// genericTokens are bundle-id components too common to identify a vendor.
var genericTokens = map[string]bool{
	"com": true, "org": true, "net": true, "io": true, "app": true, "apps": true, "co": true,
	"de": true, "uk": true, "us": true, "dev": true, "desktop": true, "mac": true, "macos": true,
	"osx": true, "helper": true, "agent": true, "electron": true, "inc": true, "ltd": true, "llc": true,
}

func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isBundleID(n string) bool { return strings.Count(n, ".") >= 2 && !strings.ContainsAny(n, " /") }

func appleID(n string) bool {
	l := strings.ToLower(n)
	return strings.HasPrefix(l, "com.apple.") || strings.HasPrefix(l, "group.com.apple.") ||
		strings.HasPrefix(l, "apple") || strings.HasSuffix(l, ".shipit")
}

// AppDirs are searched for .app bundles (one extra level for folders such as
// /Applications/Utilities).
func AppDirs(env *suggest.Env) []string {
	return []string{env.Path("/Applications"), env.Path("~/Applications"), env.Path("/System/Applications"),
		env.Path("/System/Library/CoreServices"), env.Path("/Library/Application Support")}
}

// InstalledApps reads Info.plist of every .app in AppDirs via plutil.
// Folders in AppDirs are returned too (name only).
func InstalledApps(ctx context.Context, env *suggest.Env) []App {
	var bundles []string
	for _, d := range AppDirs(env) {
		for _, n := range listDir(d) {
			p := filepath.Join(d, n)
			if strings.HasSuffix(n, ".app") {
				bundles = append(bundles, p)
				continue
			}
			if isDir(p) && !strings.HasPrefix(n, ".") {
				// A folder such as "/Applications/Adobe Creative Cloud" counts
				// as installed software even without an .app inside.
				bundles = append(bundles, p)
				for _, m := range listDir(p) {
					if strings.HasSuffix(m, ".app") {
						bundles = append(bundles, filepath.Join(p, m))
					}
				}
			}
		}
	}
	apps := make([]App, len(bundles))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, b := range bundles {
		wg.Add(1)
		go func(i int, b string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			a := App{Path: b, Name: strings.TrimSuffix(filepath.Base(b), ".app")}
			if !strings.HasSuffix(b, ".app") {
				apps[i] = a
				return
			}
			out, err := env.Run.Run(ctx, "plutil", "-convert", "json", "-o", "-", filepath.Join(b, "Contents/Info.plist"))
			if err == nil {
				var info struct {
					ID   string `json:"CFBundleIdentifier"`
					Name string `json:"CFBundleName"`
					Exe  string `json:"CFBundleExecutable"`
				}
				if json.Unmarshal(out, &info) == nil {
					a.BundleID, a.Executable = info.ID, info.Exe
					if info.Name != "" {
						a.Executable += " " + info.Name
					}
				}
			}
			apps[i] = a
		}(i, b)
	}
	wg.Wait()
	return apps
}

// matcher answers "does some installed software own this name?".
type matcher struct {
	ids    []string        // lower-case bundle ids
	tokens map[string]bool // normalized names, executables, vendor components
}

func newMatcher(apps []App, extra []string) *matcher {
	m := &matcher{tokens: map[string]bool{}}
	addTok := func(s string) {
		if t := norm(s); len(t) >= 3 && !genericTokens[t] {
			m.tokens[t] = true
		}
	}
	for _, a := range apps {
		if a.BundleID != "" {
			id := strings.ToLower(a.BundleID)
			m.ids = append(m.ids, id)
			for _, c := range strings.Split(id, ".") {
				addTok(c)
			}
		}
		addTok(a.Name)
		for _, w := range strings.Fields(a.Executable) {
			addTok(w)
		}
		addTok(a.Executable)
	}
	for _, e := range extra {
		addTok(e)
	}
	return m
}

func (m *matcher) ownsID(id string) bool {
	id = strings.ToLower(id)
	for _, a := range m.ids {
		if id == a || strings.HasPrefix(id, a+".") || strings.HasPrefix(a, id+".") {
			return true
		}
	}
	// Vendor/product components ("com.electron.wispr-flow" ~ "Wispr Flow").
	parts := strings.Split(id, ".")
	for _, c := range parts[1:] {
		if t := norm(c); len(t) >= 4 && !genericTokens[t] && m.tokens[t] {
			return true
		}
	}
	return false
}

func (m *matcher) ownsName(n string) bool {
	nn := norm(n)
	if len(nn) < 3 {
		return true // too short to judge: assume owned
	}
	for t := range m.tokens {
		if t == nn || len(t) >= 4 && (strings.Contains(nn, t) || strings.Contains(t, nn)) {
			return true
		}
	}
	return false
}

// toolForID reports whether a command-line tool named like a component of
// the bundle id is installed ("org.swift.swiftpm" belongs to swift).
func toolForID(env *suggest.Env, id string) bool {
	if env.LookPath == nil {
		return false
	}
	for _, c := range strings.Split(strings.ToLower(id), ".")[1:] {
		if len(c) >= 3 && !genericTokens[c] && env.LookPath(c) {
			return true
		}
	}
	return false
}

// libraryPlaces are the ~/Library folders where apps leave data. byName
// means entries without a bundle id (plain app names) are judged too;
// elsewhere only bundle-id names can be matched reliably. strip removes a
// per-place decoration before matching ("com.foo.savedState").
var libraryPlaces = []struct {
	dir, short string
	byName     bool
	strip      func(string) string
}{
	{"Application Support", "App Support", true, nil},
	{"Containers", "Containers", false, nil},
	{"Group Containers", "Group Containers", false, groupID},
	{"Caches", "Caches", false, nil},
	{"HTTPStorages", "HTTPStorages", false, func(n string) string { return strings.TrimSuffix(n, ".binarycookies") }},
	{"WebKit", "WebKit", false, nil},
	{"Saved Application State", "Saved State", false, func(n string) string { return strings.TrimSuffix(n, ".savedState") }},
	{"Logs", "Logs", false, nil},
}

// groupID turns a Group Containers name into a bundle-id-like name:
// "group.com.docker" -> "com.docker", "HUAQ24HBR6.dev.orbstack" -> "dev.orbstack".
func groupID(n string) string {
	if strings.HasPrefix(n, "group.") {
		return strings.TrimPrefix(n, "group.")
	}
	if i := strings.IndexByte(n, '.'); i == 10 && strings.ToUpper(n[:i]) == n[:i] {
		return n[i+1:]
	}
	return n
}

// leftoverActive: entries written to within this window still have an owner
// (an app in an odd place, a CLI tool, a build step) and are skipped.
const leftoverActive = 14 * 24 * time.Hour

// smallLeftoverMin is the floor for leftovers folded into the
// "smaller leftovers" summary.
var smallLeftoverMin int64 = 5 << 20

// appKey groups the leftovers of one app across places: a plain name is its
// own key; a bundle id joins a named group when one of its components equals
// that name ("dev.kiro.desktop" joins "Kiro"), otherwise it is its own key.
func appKey(name string, isID bool, named map[string]string) (key, label string) {
	if !isID {
		return norm(name), name
	}
	for _, c := range strings.Split(strings.ToLower(name), ".")[1:] {
		if t := norm(c); len(t) >= 3 && !genericTokens[t] {
			if l, ok := named[t]; ok {
				return t, l
			}
		}
	}
	return strings.ToLower(name), name
}

// Check implements suggest.Rule.
func (r *AppLeftovers) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	load := r.Apps
	if load == nil {
		load = InstalledApps
	}
	apps := load(ctx, env)
	if len(apps) == 0 {
		return nil, nil // could not list apps: everything would look orphaned
	}
	extra := lines(env.Output(ctx, "brew", "list", "-1"))
	m := newMatcher(apps, extra)

	type cand struct {
		path, place, name string
		isID              bool
	}
	var cands []cand
	for _, pl := range libraryPlaces {
		dir := env.Path("~/Library/" + pl.dir)
		for _, n := range listDir(dir) {
			if strings.HasPrefix(n, ".") {
				continue
			}
			name := n
			if pl.strip != nil {
				name = pl.strip(n)
			}
			if appleID(name) || appleID(n) {
				continue
			}
			isID := isBundleID(name)
			switch {
			case isID:
				if m.ownsID(name) || toolForID(env, name) {
					continue
				}
			case pl.byName:
				if appSupportSkip[norm(name)] || m.ownsName(name) || env.LookPath != nil && env.LookPath(strings.ToLower(name)) {
					continue
				}
			default:
				continue
			}
			cands = append(cands, cand{filepath.Join(dir, n), pl.short, name, isID})
		}
	}

	// Named groups first, so bundle ids can join them.
	named := map[string]string{}
	for _, c := range cands {
		if !c.isID {
			named[norm(c.name)] = c.name
		}
	}
	type group struct {
		s      suggest.Suggestion
		places []string
		ids    []string
	}
	groups := map[string]*group{}
	var order []string
	spotlight := map[string]bool{}
	for _, c := range cands {
		if ctxDone(ctx) {
			return nil, ctx.Err()
		}
		ms, err := env.Measure(c.path)
		if err != nil || ms.Size == 0 {
			continue
		}
		if c.isID {
			known, ok := spotlight[c.name]
			if !ok && ms.Size >= min(env.MinSize, smallLeftoverMin) {
				// Spotlight may know the app in an unusual location (only asked
				// for entries big enough to be shown).
				known = env.Output(ctx, "mdfind", "kMDItemCFBundleIdentifier == '"+c.name+"'") != ""
				spotlight[c.name] = known
			}
			if known {
				continue
			}
		}
		key, label := appKey(c.name, c.isID, named)
		g, ok := groups[key]
		if !ok {
			g = &group{s: suggest.Suggestion{ID: "app-leftovers:" + key, Label: label, Safety: suggest.Review, Paths: []string{}}}
			groups[key] = g
			order = append(order, key)
		}
		g.s.Paths = append(g.s.Paths, c.path)
		g.s.Commands = append(g.s.Commands, "rm -rf "+suggest.ShellQuote(c.path))
		g.s.AddMeasure(ms)
		if !slices.Contains(g.places, c.place) {
			g.places = append(g.places, c.place)
		}
		if c.isID && !slices.Contains(g.ids, c.name) {
			g.ids = append(g.ids, c.name)
		}
	}

	why := "No installed app matches these ~/Library entries; apps leave their data behind when moved to the Trash. Matching is heuristic: check what it is first."
	evidence := func(g *group) []string {
		ev := []string{"no match among " + strconv.Itoa(len(apps)) + " installed apps (/Applications, ~/Applications, system), Homebrew or PATH"}
		for _, id := range g.ids {
			ev = append(ev, "mdfind: no app with bundle id "+id)
		}
		if g.s.NewestMtime != 0 {
			ev = append(ev, "not modified for "+daysAgo(env.Now(), g.s.NewestMtime.Time()))
		}
		return ev
	}
	var res []suggest.Suggestion
	small := &group{s: suggest.Suggestion{
		ID: "app-leftovers:smaller", Label: "smaller leftovers", Title: "Smaller leftovers of uninstalled apps",
		Safety: suggest.Review, Paths: []string{}, Why: why,
	}}
	var smallApps []string
	for _, key := range order {
		g := groups[key]
		if g.s.NewestMtime != 0 && env.Now().Sub(g.s.NewestMtime.Time()) < leftoverActive {
			continue
		}
		g.s.Facts = []suggest.Fact{{Key: "where", Value: strings.Join(g.places, ", ")}}
		switch {
		case g.s.Effective() >= env.MinSize:
			g.s.Title = "Possible leftover of an uninstalled app: " + g.s.Label
			g.s.Why = why
			g.s.How = "rm -rf each path (if you no longer use the app; or use the app's own uninstaller)"
			if len(g.s.Paths) == 1 {
				g.s.How = g.s.Commands[0] + "   (if you no longer use the app; or use the app's own uninstaller)"
			}
			g.s.Evidence = evidence(g)
			res = append(res, g.s)
		case g.s.Effective() >= smallLeftoverMin:
			small.s.Paths = append(small.s.Paths, g.s.Paths...)
			small.s.Commands = append(small.s.Commands, g.s.Commands...)
			small.s.Size += g.s.Size
			small.s.Partial = small.s.Partial || g.s.Partial
			if g.s.NewestMtime > small.s.NewestMtime {
				small.s.NewestMtime = g.s.NewestMtime
			}
			if g.s.Reclaimable != nil {
				r := *g.s.Reclaimable
				if small.s.Reclaimable != nil {
					r += *small.s.Reclaimable
				}
				small.s.Reclaimable = &r
			}
			smallApps = append(smallApps, g.s.Label)
			small.s.Evidence = append(small.s.Evidence, g.s.Label+": "+strings.Join(g.s.Paths, ", "))
		}
	}
	if len(smallApps) >= 2 && small.s.Effective() >= env.MinSize {
		small.s.How = "rm -rf each path (if you no longer use those apps)"
		small.s.Facts = []suggest.Fact{{Key: "where", Value: strconv.Itoa(len(smallApps)) + " apps"}}
		small.s.Evidence = append([]string{strconv.Itoa(len(smallApps)) + " apps with leftovers between " + size.Format(smallLeftoverMin) + " and --min-size"}, small.s.Evidence...)
		res = append(res, small.s)
	}
	return res, nil
}
