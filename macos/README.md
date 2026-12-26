# Venik on macOS

Run these commands from the repository root with Go and Xcode Command Line Tools installed.

```sh
make macos
open ./Venik.app
```

Click the broom to see free space, the last saved scan and its error count.
The comparison uses the latest snapshot at least 24 hours old for the selected
root and capacity, or the oldest available match if history is shorter.

- **Scan Now** runs the bundled CLI with `scan / --save` and opens the results.
  Choose another root under **Settings → Choose Scan Folder**. Protected paths
  may be skipped. Check the scan summary before comparing results.
- **View Suggestions** reads the latest user-wide Venik report. **Refresh
  Suggestions** runs `venik suggest` and replaces that report. These estimates
  are independent of the selected scan folder. No cleanup commands run.
- **Settings → Launch at Login** is opt-in on macOS 13 and later. Disable it before
  moving or removing the app.
- **Settings → Send Test Notification** requests permission and tests the banner.
  If macOS denies delivery, open **Settings → Notification Settings** and
  enable **Allow Notifications** for Venik.

The menu uses the copy of the CLI in Contents/Helpers. Opening the menu
does not start a scan. The broom and app icon share a vector path in Broom.swift.

Keep the resulting `./venik` and `Venik.app` together. This CLI launches the
app executable with `--notify TITLE BODY` for each alert, even with the menu
closed. If permission is denied, check System Settings → Notifications → Venik.
The CLI reports failures so they do not start a cooldown.

The local app uses an ad hoc signature and the bundle ID
`io.github.idsulik.venik`. Use a distinct identifier in Info.plist for a fork
that should coexist with Venik. This build does not sign with Developer ID
or notarize the app.

Plain `make build`, Homebrew and existing scheduled jobs using the standalone
binary still use AppleScript. Running `make build` replaces the paired CLI.

### Existing launchd jobs on macOS 13+

The menu and background checks have independent lifetimes. Launch at Login
only starts the menu. Check the first argument of each existing
`~/Library/LaunchAgents/com.venik.*.plist` to see which CLI sends alerts.

For a private local installation, build a fresh app with `make macos`, then
embed the two Venik plists before signing the app again. The optional second
argument to the Python script selects a directory of saved original plists.

```sh
python3 macos/bundle-agents.py Venik.app
codesign --force --sign - Venik.app
codesign --verify --deep --strict Venik.app
```

This copy includes personal paths and schedules. Keep it local. Move it to
its final location before registration. For example, with the app installed
in `~/Applications`, run the following for each imported job (watch or snapshot).

```sh
app="$HOME/Applications/Venik.app/Contents/MacOS/Venik"
"$app" --agent register watch
"$app" --agent status watch
```

Registration can immediately run a check. Once the service is enabled, verify
`launchctl print gui/$(id -u)/io.github.idsulik.venik.watch`, unload the old
`com.venik.watch` job with launchctl bootout and move its plist out of
LaunchAgents to prevent duplicate alerts. Repeat for snapshot. To revert,
use `"$app" --agent unregister watch` (or snapshot), restore the original
plist and bootstrap it. Unregister bundled jobs before replacing the app.
