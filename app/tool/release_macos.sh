#!/bin/sh
# Local macOS release of the Hook App: builds a given commit of this repo in a
# clean worktree, signs it with a Developer ID (hardened runtime, secure
# timestamp), notarizes and staples it, and writes to <out-dir>:
#   shinphony-hook-app-<version>-darwin-universal.zip, its .sha256, and
#   manifest.json {commit, version, build, bundleId, teamId, sha256, archs, notarization, builtAt}.
# The ops release takes that zip pinned by its sha256 and verifies it again.
#
#   sh tool/release_macos.sh <commit> <out-dir> --build-number <n> --release [--skip-notarize]
#
# --release is required for anything that signs or talks to Apple (a dry run
# with --skip-notarize included); the script refuses whenever SHINPHONY_TEST is
# set, so a test can never reach real signing or notarization.
#
# <n> is the app's own build number (CFBundleVersion), one more than the last
# release's; it is never derived from anything, so it only ever goes up.
#
# Notary credentials come from a private env file outside the repo
# (SHINPHONY_RELEASE_ENV, default ~/.config/shinphony-hook/release.env) with
#   NOTARY_KEY_ID=<App Store Connect API key id>
#   NOTARY_ISSUER=<issuer id>
#   NOTARY_KEY_PATH=<path to the AuthKey .p8>
#   SIGN_IDENTITY=<optional SHA-1 of the Developer ID Application identity>
# The file is read, never sourced, and no value from it is printed.
# --skip-notarize stops after signing (a dry run; the zip is not publishable).
set -eu

usage() { echo "usage: $0 <commit> <out-dir> --build-number <n> --release [--skip-notarize]" >&2; exit 2; }
fail() { echo "release failed: $*" >&2; exit 1; }

[ $# -ge 2 ] || usage
commit=$1 out=$2
shift 2
notarize=yes build='' release=no
while [ $# -gt 0 ]; do
  case $1 in
    --release) release=yes; shift ;;
    --build-number) [ $# -ge 2 ] || usage; build=$2; shift 2 ;;
    --skip-notarize) notarize=no; shift ;;
    *) usage ;;
  esac
done
case $build in
  ''|0*|*[!0-9]*) fail "--build-number <positive integer> is required: the app's own build number, one more than the last release" ;;
esac
[ -z "${SHINPHONY_TEST:-}" ] || fail "SHINPHONY_TEST is set: no real signing or notarization from a test"
[ "$release" = yes ] || fail "--release is required: this signs with a Developer ID and talks to Apple"
[ "$(uname)" = Darwin ] || fail "macOS only"

here=$(cd "$(dirname "$0")" && pwd)
repo=$(git -C "$here" rev-parse --show-toplevel)
resolved=$(git -C "$repo" rev-parse --verify --quiet "$commit^{commit}" || true)
if [ -z "$resolved" ]; then
  git -C "$repo" fetch -q origin 2>/dev/null || true
  resolved=$(git -C "$repo" rev-parse --verify --quiet "$commit^{commit}" || true)
fi
[ -n "$resolved" ] || fail "unknown commit: $commit"

config=${SHINPHONY_RELEASE_ENV:-$HOME/.config/shinphony-hook/release.env}
setting() { sed -n "s/^$1=//p" "$config" | tail -1; }
if [ "$notarize" = yes ]; then
  [ -f "$config" ] || fail "notary config missing: create it or set SHINPHONY_RELEASE_ENV (see the header of this script)"
  key_id=$(setting NOTARY_KEY_ID) issuer=$(setting NOTARY_ISSUER) key_path=$(setting NOTARY_KEY_PATH)
  [ -n "$key_id" ] && [ -n "$issuer" ] && [ -n "$key_path" ] || fail "notary config incomplete: NOTARY_KEY_ID, NOTARY_ISSUER and NOTARY_KEY_PATH are required"
  [ -f "$key_path" ] || fail "notary key file missing (NOTARY_KEY_PATH)"
fi
identity=''
[ -f "$config" ] && identity=$(setting SIGN_IDENTITY)

if [ -e "$out" ] && [ -n "$(ls -A "$out" 2>/dev/null)" ]; then fail "out-dir is not empty: $out"; fi

work=$(mktemp -d)
src="$work/src"
cleanup() {
  git -C "$repo" worktree remove --force "$src" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
git -C "$repo" worktree add -q --detach "$src" "$resolved"
app_dir="$src/app"
[ -f "$app_dir/tool/sign_macos.sh" ] || fail "commit $resolved has no app/tool/sign_macos.sh"

echo "building $resolved"
(cd "$app_dir" && { flutter pub get --offline >/dev/null 2>&1 || flutter pub get >/dev/null; } &&
  git checkout -q -- pubspec.lock && flutter build macos --release --build-number "$build" >/dev/null)
built="$app_dir/build/macos/Build/Products/Release/Shinphony Hook.app"
[ -d "$built" ] || fail "no app was built"

staged="$work/stage/Shinphony Hook.app"
SHINPHONY_HOOK_SIGN_IDENTITY="$identity" sh "$app_dir/tool/sign_macos.sh" "$built" "$staged" >/dev/null 2>&1 ||
  fail "signing failed (run app/tool/sign_macos.sh by hand to see why)"

notary_id='' notary_status=skipped
if [ "$notarize" = yes ]; then
  ditto -c -k --keepParent "$staged" "$work/submit.zip"
  echo "notarizing (this waits for Apple)"
  xcrun notarytool submit "$work/submit.zip" --key "$key_path" --key-id "$key_id" --issuer "$issuer" \
    --wait --output-format json >"$work/notary.json" 2>"$work/notary.err" || true
  notary_id=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("id",""))' "$work/notary.json" 2>/dev/null || true)
  notary_status=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("status",""))' "$work/notary.json" 2>/dev/null || true)
  if [ "$notary_status" != Accepted ]; then
    mkdir -p "$out"
    if [ -n "$notary_id" ]; then
      xcrun notarytool log "$notary_id" --key "$key_path" --key-id "$key_id" --issuer "$issuer" \
        "$out/notary-log.json" >/dev/null 2>&1 || true
    fi
    fail "notarization status '${notary_status:-none}' (id ${notary_id:-none}); log in $out/notary-log.json if Apple gave one"
  fi
  xcrun stapler staple "$staged" >/dev/null || fail "stapling failed"
fi

version=$(sed -n 's/^version: *\([^+ ]*\).*/\1/p' "$app_dir/pubspec.yaml")
mkdir -p "$out"
name="shinphony-hook-app-$version-darwin-universal.zip"
ditto -c -k --keepParent "$staged" "$out/$name"
sha=$(shasum -a 256 "$out/$name" | awk '{print $1}')
echo "$sha  $name" >"$out/$name.sha256"
team=$(codesign -dv "$staged" 2>&1 | sed -n 's/^TeamIdentifier=//p')
archs=$(lipo -archs "$staged/Contents/MacOS/Shinphony Hook")
python3 - "$out/manifest.json" <<PY
import json, sys, datetime
json.dump({
  "v": 1, "commit": "$resolved", "version": "$version", "build": $build,
  "bundleId": "net.potafree.shinphony.hook", "teamId": "$team", "file": "$name", "sha256": "$sha",
  "archs": "$archs".split(), "notarization": {"status": "$notary_status", "id": "$notary_id"},
  "builtAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
}, open(sys.argv[1], "w"), indent=2)
PY

if [ "$notarize" = yes ]; then
  sh "$here/verify_macos_release.sh" "$out/$name" --sha256 "$sha" --team "$team" --build-number "$build"
else
  sh "$here/verify_macos_release.sh" "$out/$name" --sha256 "$sha" --team "$team" --build-number "$build" --unnotarized
fi
echo "$out/$name"
