#!/bin/sh
# Builds a local macOS Release of the Hook App and zips it (unsigned beyond
# Flutter's ad-hoc signature; Developer ID signing and notarization come later).
#
#   sh tool/package_macos.sh [out-dir]     build, check, zip (default: dist/)
#   sh tool/package_macos.sh --verify X.app   only check a built bundle
#
# Output: <out>/Shinphony Hook.app, <out>/shinphony-hook-app-<version>-macos.zip
# and its .sha256. pubspec.lock is restored afterwards, so a local pub mirror
# never leaks into the tree.
set -eu

bundle_id=net.potafree.shinphony.hook

verify() {
  app=$1
  plist="$app/Contents/Info.plist"
  [ -f "$plist" ] || { echo "not an app bundle: $app" >&2; return 1; }
  id=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$plist" 2>/dev/null || true)
  [ "$id" = "$bundle_id" ] || { echo "bundle id is '$id', want $bundle_id" >&2; return 1; }
  ui=$(/usr/libexec/PlistBuddy -c 'Print :LSUIElement' "$plist" 2>/dev/null || true)
  [ "$ui" = true ] || { echo "LSUIElement is not true: the app would show in the Dock" >&2; return 1; }
  exe=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$plist" 2>/dev/null || true)
  [ -n "$exe" ] && [ -x "$app/Contents/MacOS/$exe" ] || { echo "no executable '$exe'" >&2; return 1; }
  echo "ok: $app ($id, $(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$plist" 2>/dev/null))"
}

if [ "${1:-}" = --verify ]; then
  [ $# = 2 ] || { echo "usage: $0 --verify <app>" >&2; exit 2; }
  verify "$2"
  exit
fi

[ "$(uname)" = Darwin ] || { echo "macOS only" >&2; exit 2; }
root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-$root/dist}
mkdir -p "$out"
out=$(cd "$out" && pwd)

lock_backup=$(mktemp)
cp "$root/pubspec.lock" "$lock_backup"
trap 'cp "$lock_backup" "$root/pubspec.lock"; rm -f "$lock_backup"' EXIT

cd "$root"
flutter build macos --release
built="$root/build/macos/Build/Products/Release/Shinphony Hook.app"
verify "$built"

version=$(sed -n 's/^version: *\([^+ ]*\).*/\1/p' pubspec.yaml)
rm -rf "$out/Shinphony Hook.app"
ditto "$built" "$out/Shinphony Hook.app"
zip="$out/shinphony-hook-app-$version-macos.zip"
rm -f "$zip"
ditto -c -k --keepParent "$out/Shinphony Hook.app" "$zip"
(cd "$out" && shasum -a 256 "$(basename "$zip")" > "$(basename "$zip").sha256")
codesign -dv "$out/Shinphony Hook.app" 2>&1 | grep -E '^(Identifier|Signature|TeamIdentifier)=' || true
echo "$zip"
