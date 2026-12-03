#!/bin/sh
# Signs a Release build of the Hook App with a Developer ID (hardened runtime)
# and installs it at ~/Applications/Shinphony Hook.app, where the Screen
# Recording and Accessibility grants stay attached to the same signature.
#
#   flutter build macos --release
#   sh tool/sign_macos.sh [app] [destination]
#
# The identity is the first "Developer ID Application" in the keychain, or the
# SHA-1 in SHINPHONY_HOOK_SIGN_IDENTITY. Set SHINPHONY_HOOK_SIGN_TIMESTAMP=none
# to sign without a secure timestamp (no network; fine for a local install).
set -eu

app=${1:-build/macos/Build/Products/Release/Shinphony Hook.app}
dest=${2:-$HOME/Applications/Shinphony Hook.app}
bundle_id=net.potafree.shinphony.hook
here=$(cd "$(dirname "$0")/.." && pwd)
entitlements=$here/macos/Runner/Release.entitlements

[ -d "$app" ] || { echo "no app at $app" >&2; exit 1; }
id=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$app/Contents/Info.plist")
[ "$id" = "$bundle_id" ] || { echo "unexpected bundle id $id" >&2; exit 1; }

identity=${SHINPHONY_HOOK_SIGN_IDENTITY:-$(security find-identity -v -p codesigning |
  awk '/"Developer ID Application: / { print $2; exit }')}
[ -n "$identity" ] || { echo "no Developer ID Application identity in the keychain" >&2; exit 1; }

timestamp=--timestamp
[ "${SHINPHONY_HOOK_SIGN_TIMESTAMP:-}" = none ] && timestamp=--timestamp=none

sign() { codesign --force --options runtime "$timestamp" --sign "$identity" "$@" >/dev/null; }

# Inside out: nested code first, the app last.
find "$app/Contents/Frameworks" -type f \( -name '*.dylib' -o -perm -u+x \) -print | while IFS= read -r f; do
  if file -b "$f" | grep -q 'Mach-O'; then sign "$f"; fi
done
for fw in "$app"/Contents/Frameworks/*.framework; do
  [ -d "$fw" ] && sign "$fw"
done
sign --entitlements "$entitlements" "$app"
codesign --verify --strict --deep "$app"
codesign -d --verbose=2 "$app" 2>&1 | grep -q 'flags=0x10000(runtime)' || { echo "hardened runtime missing" >&2; exit 1; }

if [ -e "$dest" ]; then
  old=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$dest/Contents/Info.plist" 2>/dev/null || true)
  [ "$old" = "$bundle_id" ] || { echo "refusing to replace $dest (not the Hook App)" >&2; exit 1; }
  rm -rf "${dest:?}"
fi
mkdir -p "$(dirname "$dest")"
ditto "$app" "$dest"
codesign --verify --strict --deep "$dest"
echo "installed: $dest (signed, hardened runtime)"
