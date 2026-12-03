#!/bin/sh
# Tests the checks of release_macos.sh and verify_macos_release.sh without
# building, signing or notarizing anything.
#   sh tool/test_release_macos.sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fails=0

check() { # want(ok|fail) label pattern-in-output command...
  want=$1 label=$2 pattern=$3
  shift 3
  if "$@" >"$work/out" 2>&1; then got=ok; else got=fail; fi
  if [ "$got" != "$want" ]; then
    echo "FAIL $label (got $got)"; cat "$work/out"; fails=$((fails + 1))
  elif [ -n "$pattern" ] && ! grep -q -- "$pattern" "$work/out"; then
    echo "FAIL $label (no '$pattern' in the output)"; cat "$work/out"; fails=$((fails + 1))
  else
    echo "ok   $label"
  fi
}

zip_of() { # name bundle-id -> zip path; an ad-hoc signed fake bundle
  app="$work/$1/Shinphony Hook.app"
  mkdir -p "$app/Contents/MacOS"
  cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>$2</string>
<key>CFBundleExecutable</key><string>Shinphony Hook</string>
<key>CFBundleShortVersionString</key><string>0.1.0</string>
<key>LSUIElement</key><true/>
</dict></plist>
PLIST
  cp /usr/bin/true "$app/Contents/MacOS/Shinphony Hook"
  codesign --force --sign - "$app" >/dev/null 2>&1
  ditto -c -k --keepParent "$app" "$work/$1.zip"
  echo "$work/$1.zip"
}

verify="$here/verify_macos_release.sh"
good_id=$(zip_of adhoc net.potafree.shinphony.hook)
other_id=$(zip_of other net.potafree.shinphony.other)

check fail "verify: no arguments"            "usage"           sh "$verify"
check fail "verify: missing zip"             "no such zip"     sh "$verify" "$work/none.zip"
check fail "verify: sha256 mismatch"         "sha256"          sh "$verify" "$good_id" --sha256 0000
check fail "verify: wrong bundle id"         "bundle id"       sh "$verify" "$other_id"
check fail "verify: ad-hoc signature"        "Developer ID"    sh "$verify" "$good_id"
check fail "verify: team id is required"     "--team"          sh "$verify" "$good_id" --team
check fail "verify: build number differs"    "build number"    sh "$verify" "$good_id" --build-number 2

release="$here/release_macos.sh"
# Never a real release from a test: SHINPHONY_TEST makes the script refuse to
# sign or notarize, and without a notary config every later refusal below also
# happens before anything is built or sent to Apple.
SHINPHONY_TEST=1
SHINPHONY_RELEASE_ENV="$work/no-config.env"
export SHINPHONY_TEST SHINPHONY_RELEASE_ENV
repo=$(git -C "$here" rev-parse --show-toplevel)
head=$(git -C "$repo" rev-parse HEAD)
# Each case would also fail later (no config, or an unknown commit), so even a
# script without the guard never builds here.
check fail "release: refused without --release"       "--release" \
  env -u SHINPHONY_TEST sh "$release" "$head" "$work/outA" --build-number 2
check fail "release: dry run also needs --release"     "--release" \
  env -u SHINPHONY_TEST sh "$release" 0123456789abcdef0123 "$work/outA" --build-number 2 --skip-notarize
check fail "release: refused under SHINPHONY_TEST"     "SHINPHONY_TEST" \
  sh "$release" "$head" "$work/outA" --build-number 2 --release
check fail "release: no arguments"           "usage"           sh "$release"
check fail "release: no build number"       "--build-number"  sh "$release" "$head" "$work/out0"
check fail "release: build number not a positive integer" "--build-number" sh "$release" "$head" "$work/out0" --build-number 1.2
check fail "release: build number zero"     "--build-number"  sh "$release" "$head" "$work/out0" --build-number 0
check fail "release: unknown commit"         "unknown commit" \
  env -u SHINPHONY_TEST sh "$release" 0123456789abcdef0123 "$work/out1" --build-number 2 --release
check fail "release: notary config missing"  "notary config" \
  env -u SHINPHONY_TEST SHINPHONY_RELEASE_ENV="$work/missing.env" sh "$release" "$head" "$work/out2" --build-number 2 --release
printf 'NOTARY_KEY_ID=ABC\nNOTARY_ISSUER=00000000-0000-0000-0000-000000000000\nNOTARY_KEY_PATH=%s\n' \
  "$work/nokey.p8" > "$work/partial.env"
check fail "release: notary key file missing" "notary key" \
  env -u SHINPHONY_TEST SHINPHONY_RELEASE_ENV="$work/partial.env" sh "$release" "$head" "$work/out3" --build-number 2 --release
if grep -q "nokey.p8" "$work/out"; then echo "FAIL release: printed the key path"; fails=$((fails + 1)); else echo "ok   release: key path never printed"; fi
[ ! -e "$work/outA" ] && [ ! -e "$work/out0" ] && [ ! -e "$work/out1" ] && [ ! -e "$work/out2" ] && [ ! -e "$work/out3" ] && echo "ok   release: nothing built on a refusal" ||
  { echo "FAIL release: wrote output on a refusal"; fails=$((fails + 1)); }

[ "$fails" = 0 ] && echo "all passed" || { echo "$fails failed"; exit 1; }
