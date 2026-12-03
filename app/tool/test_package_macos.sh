#!/bin/sh
# Tests the bundle check of package_macos.sh on fake bundles (no build).
#   sh tool/test_package_macos.sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fails=0

bundle() { # name bundle-id ui-element executable?
  app="$work/$1.app"
  mkdir -p "$app/Contents/MacOS"
  cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>$2</string>
<key>CFBundleExecutable</key><string>Shinphony Hook</string>
<key>CFBundleShortVersionString</key><string>0.1.0</string>
<key>LSUIElement</key><$3/>
</dict></plist>
PLIST
  if [ "$4" = yes ]; then printf '#!/bin/sh\n' > "$app/Contents/MacOS/Shinphony Hook"; chmod +x "$app/Contents/MacOS/Shinphony Hook"; fi
  echo "$app"
}

expect() { # want(ok|fail) label app
  if sh "$here/package_macos.sh" --verify "$3" >"$work/out" 2>&1; then got=ok; else got=fail; fi
  if [ "$got" = "$1" ]; then echo "ok   $2"; else echo "FAIL $2 (got $got)"; cat "$work/out"; fails=$((fails + 1)); fi
}

expect ok   "a good bundle"          "$(bundle good net.potafree.shinphony.hook true yes)"
expect fail "wrong bundle id"        "$(bundle wrongid net.potafree.shinphony.other true yes)"
expect fail "shows in the Dock"      "$(bundle dock net.potafree.shinphony.hook false yes)"
expect fail "no executable"          "$(bundle noexe net.potafree.shinphony.hook true no)"
expect fail "not a bundle"           "$work/missing.app"
[ "$fails" = 0 ] && echo "all passed" || { echo "$fails failed"; exit 1; }
