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
