package rules

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/idsulik/venik/internal/suggest"
)

// Android reports emulator AVDs and SDK system images with their age.
type Android struct{}

// ID implements suggest.Rule.
func (Android) ID() string { return "android-emulators" }

// Title implements suggest.Titled.
func (Android) Title() string { return "Android emulators and system images" }

// Check implements suggest.Rule.
func (Android) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	var res []suggest.Suggestion
	now := env.Now()
	avdDir := env.Path("~/.android/avd")
	for _, n := range listDir(avdDir) {
		if !strings.HasSuffix(n, ".avd") || ctxDone(ctx) {
			continue
		}
		name := strings.TrimSuffix(n, ".avd")
		s := suggest.Suggestion{
			ID: "android-emulators:avd/" + name, Title: "Android emulator " + name, Label: "emulator " + name, Safety: suggest.Review,
			Why: "An Android Virtual Device with its disk images and snapshots; delete emulators you no longer use.",
			How: "Android Studio > Device Manager > Delete, or: avdmanager delete avd -n " + suggest.ShellQuote(name),
		}
		if s, ok := measured(env, s, filepath.Join(avdDir, n)); ok {
			if s.NewestMtime > 0 {
				s.Evidence = []string{"last modified " + daysAgo(now, s.NewestMtime.Time()) + " ago"}
			}
			res = append(res, s)
		}
	}
	sdk := env.Path("~/Library/Android/sdk")
	if env.OS() == "linux" {
		sdk = env.Path("~/Android/Sdk")
	}
	if p := env.Path("$ANDROID_HOME"); p != "" {
		sdk = p
	} else if p := env.Path("$ANDROID_SDK_ROOT"); p != "" {
		sdk = p
	}
	imgDir := filepath.Join(sdk, "system-images")
	for _, api := range listDir(imgDir) {
		for _, tag := range listDir(filepath.Join(imgDir, api)) {
			for _, abi := range listDir(filepath.Join(imgDir, api, tag)) {
				if ctxDone(ctx) {
					return res, ctx.Err()
				}
				p := filepath.Join(imgDir, api, tag, abi)
				if !isDir(p) {
					continue
				}
				pkg := "system-images;" + api + ";" + tag + ";" + abi
				s := suggest.Suggestion{
					ID: "android-emulators:" + pkg, Title: "Android system image " + api + " " + tag + " " + abi, Label: "image " + api + " " + abi, Safety: suggest.Review,
					Why: "Emulator system image; only needed by AVDs that use it, re-downloadable with the SDK manager.",
					How: "sdkmanager --uninstall " + suggest.ShellQuote(pkg) + "   (or Android Studio > SDK Manager)",
				}
				if s, ok := measured(env, s, p); ok {
					if s.NewestMtime > 0 {
						s.Evidence = []string{"installed/modified " + daysAgo(now, s.NewestMtime.Time()) + " ago"}
					}
					res = append(res, s)
				}
			}
		}
	}
	return res, nil
}
