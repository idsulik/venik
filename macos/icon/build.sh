#!/bin/sh
set -eu
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/Venik.iconset"
xcrun swiftc -module-cache-path "${TMPDIR:-/tmp}/venik-swift-cache" macos/Broom.swift macos/icon/main.swift -o "$tmp/icon"
"$tmp/icon" "$tmp/Venik.iconset"
iconutil -c icns "$tmp/Venik.iconset" -o "$1"
