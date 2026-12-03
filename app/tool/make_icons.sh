#!/bin/sh
# Derives every app and tray icon from assets/icon/app_icon_1024.png (macOS
# tile with margin) and draws the macOS menu bar template. macOS only (sips).
#   sh tool/make_icons.sh
set -eu
cd "$(dirname "$0")/.."
src=assets/icon/app_icon_1024.png
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# macOS: the tile with its margin, as Apple's grid expects.
set_dir=macos/Runner/Assets.xcassets/AppIcon.appiconset
for n in 16 32 64 128 256 512 1024; do
  sips -s format png -z $n $n "$src" --out "$set_dir/app_icon_$n.png" >/dev/null
done

# Windows, Linux and the colour tray: the tile without the macOS margin.
sips -s format png --cropToHeightWidth 880 880 "$src" --out "$work/tile.png" >/dev/null
for n in 16 24 32 48 64 256; do
  sips -s format png -z $n $n "$work/tile.png" --out "$work/$n.png" >/dev/null
done
python3 tool/png_to_ico.py "$work/16.png" "$work/24.png" "$work/32.png" "$work/48.png" "$work/64.png" "$work/256.png" \
  windows/runner/resources/app_icon.ico
cp "$work/256.png" assets/icon/app_icon_256.png
cp "$work/64.png" assets/tray/tray.png
python3 tool/png_to_ico.py "$work/16.png" "$work/24.png" "$work/32.png" assets/tray/tray.ico
swift tool/make_tray_icons.swift assets/tray
