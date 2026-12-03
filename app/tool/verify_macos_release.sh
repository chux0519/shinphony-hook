#!/bin/sh
# Verifies a macOS release zip of the Hook App before it is published:
# bundle id, a strict Developer ID signature with the hardened runtime, both
# architectures, the stapled notarization ticket and Gatekeeper's verdict.
#
#   sh tool/verify_macos_release.sh <zip> [--sha256 <hex>] [--team <team id>] [--build-number <n>] [--unnotarized]
#
# --unnotarized skips the stapler and Gatekeeper checks (a local dry run only).
set -eu

bundle_id=net.potafree.shinphony.hook
usage() { echo "usage: $0 <zip> [--sha256 <hex>] [--team <team id>] [--build-number <n>] [--unnotarized]" >&2; exit 2; }
fail() { echo "verify failed: $*" >&2; exit 1; }

[ $# -ge 1 ] || usage
zip=$1
shift
want_sha='' team='' want_build='' notarized=yes
while [ $# -gt 0 ]; do
  case $1 in
    --sha256) [ $# -ge 2 ] || { echo "--sha256 needs a value" >&2; exit 2; }; want_sha=$2; shift 2 ;;
    --team) [ $# -ge 2 ] || { echo "--team needs a value" >&2; exit 2; }; team=$2; shift 2 ;;
    --build-number) [ $# -ge 2 ] || { echo "--build-number needs a value" >&2; exit 2; }; want_build=$2; shift 2 ;;
    --unnotarized) notarized=no; shift ;;
    *) usage ;;
  esac
done
[ -f "$zip" ] || fail "no such zip: $zip"

if [ -n "$want_sha" ]; then
  got=$(shasum -a 256 "$zip" | awk '{print $1}')
  [ "$got" = "$want_sha" ] || fail "sha256 is $got, want $want_sha"
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
ditto -x -k "$zip" "$work"
set -- "$work"/*.app
[ $# = 1 ] && [ -d "$1" ] || fail "the zip must hold exactly one .app at its top"
app=$1

id=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$app/Contents/Info.plist" 2>/dev/null || true)
[ "$id" = "$bundle_id" ] || fail "bundle id is '$id', want $bundle_id"
version=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$app/Contents/Info.plist" 2>/dev/null || true)
build=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleVersion' "$app/Contents/Info.plist" 2>/dev/null || true)
[ -z "$want_build" ] || [ "$build" = "$want_build" ] || fail "build number is '$build', want $want_build"

codesign --verify --strict --deep "$app" 2>"$work/codesign.txt" || fail "signature invalid: $(cat "$work/codesign.txt")"
codesign -dv --verbose=2 "$app" 2>"$work/info.txt" || true
grep -q '^Authority=Developer ID Application: ' "$work/info.txt" || fail "not signed with a Developer ID Application certificate"
grep -q 'flags=0x10000(runtime)' "$work/info.txt" || fail "hardened runtime is off"
got_team=$(sed -n 's/^TeamIdentifier=//p' "$work/info.txt")
[ -z "$team" ] || [ "$got_team" = "$team" ] || fail "team is '$got_team', want $team"

exe=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$app/Contents/Info.plist")
archs=$(lipo -archs "$app/Contents/MacOS/$exe" 2>/dev/null || true)
case " $archs " in *" arm64 "*) ;; *) fail "no arm64 slice ($archs)" ;; esac
case " $archs " in *" x86_64 "*) ;; *) fail "no x86_64 slice ($archs)" ;; esac

if [ "$notarized" = yes ]; then
  xcrun stapler validate "$app" >"$work/staple.txt" 2>&1 || fail "no valid stapled ticket: $(tail -1 "$work/staple.txt")"
  spctl -a -t exec -vv "$app" >"$work/spctl.txt" 2>&1 || fail "Gatekeeper rejects it: $(cat "$work/spctl.txt")"
  grep -q 'source=Notarized Developer ID' "$work/spctl.txt" || fail "Gatekeeper source is not Notarized Developer ID"
fi

echo "verified: $id $version ($build), team $got_team, $archs, $([ "$notarized" = yes ] && echo 'notarized and stapled' || echo 'not notarized (dry run)')"
