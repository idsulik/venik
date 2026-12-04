package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
)

// SimRuntimes suggests deleting iOS/watchOS/tvOS/visionOS simulator runtimes
// that were never used or not used for 60 days, except the ones matching the
// current Xcode SDKs.
type SimRuntimes struct{}

// ID implements suggest.Rule.
func (SimRuntimes) ID() string { return "simulator-runtimes" }

// Title implements suggest.Titled.
func (SimRuntimes) Title() string { return "Unused simulator runtimes (simctl)" }

// SimUnusedFor is how long a runtime must be unused to be suggested.
const SimUnusedFor = 60 * 24 * time.Hour

type simRuntime struct {
	Identifier         string     `json:"identifier"`
	Version            string     `json:"version"`
	Build              string     `json:"build"`
	RuntimeIdentifier  string     `json:"runtimeIdentifier"`
	PlatformIdentifier string     `json:"platformIdentifier"`
	Path               string     `json:"path"`
	SizeBytes          int64      `json:"sizeBytes"`
	LastUsedAt         *time.Time `json:"lastUsedAt"`
	Deletable          bool       `json:"deletable"`
}

var sdkRe = regexp.MustCompile(`-sdk\s+([a-z]+simulator)([0-9.]+)`)

// currentSDKs maps a simulator platform ("iphonesimulator") to the SDK
// version of the selected Xcode.
func currentSDKs(out string) map[string]string {
	m := map[string]string{}
	for _, g := range sdkRe.FindAllStringSubmatch(out, -1) {
		m[g[1]] = g[2]
	}
	return m
}

func platformName(id string) string { // com.apple.platform.iphonesimulator -> iphonesimulator
	return id[strings.LastIndexByte(id, '.')+1:]
}

func displayPlatform(p string) string {
	switch p {
	case "iphonesimulator":
		return "iOS"
	case "watchsimulator":
		return "watchOS"
	case "appletvsimulator":
		return "tvOS"
	case "xrsimulator":
		return "visionOS"
	}
	return p
}

// sameVersion compares versions by major.minor ("18.2" == "18.2.1").
func sameVersion(a, b string) bool {
	mm := func(v string) string {
		p := strings.Split(v, ".")
		if len(p) > 2 {
			p = p[:2]
		}
		return strings.Join(p, ".")
	}
	return mm(a) == mm(b)
}

// Check implements suggest.Rule.
func (SimRuntimes) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	out, err := env.Run.Run(ctx, "xcrun", "simctl", "runtime", "list", "-j")
	if err != nil {
		return nil, nil // no Xcode / simctl: rule does not apply
	}
	var rts map[string]simRuntime
	if err := json.Unmarshal(out, &rts); err != nil {
		return nil, fmt.Errorf("simctl runtime list: %w", err)
	}
	sdks := currentSDKs(env.Output(ctx, "xcodebuild", "-showsdks"))
	now := env.Now()
	var res []suggest.Suggestion
	for id, rt := range rts {
		if rt.Identifier == "" {
			rt.Identifier = id
		}
		plat := platformName(rt.PlatformIdentifier)
		name := fmt.Sprintf("%s %s simulator runtime (%s)", displayPlatform(plat), rt.Version, rt.Build)
		if !rt.Deletable || rt.SizeBytes < env.MinSize {
			continue
		}
		if v, ok := sdks[plat]; ok && sameVersion(v, rt.Version) {
			continue // matches the current Xcode SDK
		}
		var ev []string
		safety := suggest.Safe
		switch {
		case rt.LastUsedAt == nil:
			ev = append(ev, "never used per simctl")
		case now.Sub(*rt.LastUsedAt) > SimUnusedFor:
			ev = append(ev, fmt.Sprintf("last used %s (%s ago) per simctl", rt.LastUsedAt.Format("2006-01-02"), daysAgo(now, *rt.LastUsedAt)))
			safety = suggest.Review
		default:
			continue
		}
		if v, ok := sdks[plat]; ok {
			ev = append(ev, fmt.Sprintf("current Xcode SDK: %s %s", displayPlatform(plat), v))
		}
		r := rt.SizeBytes
		paths := []string{}
		if rt.Path != "" {
			paths = append(paths, rt.Path)
		}
		res = append(res, suggest.Suggestion{
			ID: "simulator-runtimes:" + rt.Identifier, Title: name, Paths: paths,
			Size: rt.SizeBytes, Reclaimable: &r, Safety: safety,
			Why:      "Simulator runtimes are multi-GB disk images; Xcode can download this version again if a project needs it. Simulators (devices) on it become unavailable.",
			How:      "xcrun simctl runtime delete " + rt.Identifier + "   (or Xcode > Settings > Components)",
			Commands: []string{"xcrun simctl runtime delete " + rt.Identifier},
			Evidence: append(ev, "size "+size.Format(rt.SizeBytes)+" per simctl"),
		})
	}
	return res, nil
}

// SimUnavailable reports simulator devices whose runtime is gone.
type SimUnavailable struct{}

// ID implements suggest.Rule.
func (SimUnavailable) ID() string { return "simulator-unavailable-devices" }

// Title implements suggest.Titled.
func (SimUnavailable) Title() string { return "Unavailable simulator devices" }

// Check implements suggest.Rule.
func (SimUnavailable) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	out, err := env.Run.Run(ctx, "xcrun", "simctl", "list", "devices", "unavailable", "-j")
	if err != nil {
		return nil, nil
	}
	var doc struct {
		Devices map[string][]struct {
			Name     string `json:"name"`
			UDID     string `json:"udid"`
			DataPath string `json:"dataPath"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("simctl list devices: %w", err)
	}
	s := suggest.Suggestion{
		ID:       "simulator-unavailable-devices",
		Title:    "Unavailable simulator devices",
		Safety:   suggest.Safe,
		Why:      "Simulator devices whose runtime is no longer installed cannot boot; their data only takes space.",
		How:      "xcrun simctl delete unavailable",
		Commands: []string{"xcrun simctl delete unavailable"},
		Paths:    []string{},
	}
	n := 0
	for _, devs := range doc.Devices {
		for _, d := range devs {
			n++
			if d.DataPath == "" {
				continue
			}
			dir := strings.TrimSuffix(d.DataPath, "/data")
			if m, err := env.Measure(dir); err == nil {
				s.Paths = append(s.Paths, dir)
				s.AddMeasure(m)
			}
		}
	}
	if n == 0 || s.Size < env.MinSize {
		return nil, nil
	}
	s.Evidence = []string{fmt.Sprintf("%d device(s) listed by `xcrun simctl list devices unavailable`", n)}
	return []suggest.Suggestion{s}, nil
}
