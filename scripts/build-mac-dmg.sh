#!/bin/bash
# Package dist/TabletDeck.app (from scripts/build-mac-app.sh --release) as a disk image: the
# app next to a shortcut to Applications, to drag it across, the Mac's usual way to install.
#   scripts/build-mac-dmg.sh [out.dmg]      default: dist/TabletDeck-<version>-macos.dmg
# The version comes from the app's Info.plist.
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
APP="$DIR/dist/TabletDeck.app"
[ -d "$APP" ] || { echo "build the app first: scripts/build-mac-app.sh --release"; exit 1; }
VERSION="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$APP/Contents/Info.plist")"
OUT="${1:-$DIR/dist/TabletDeck-$VERSION-macos.dmg}"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT

STAGE="$TMP/TabletDeck"
mkdir -p "$STAGE"
ditto "$APP" "$STAGE/TabletDeck.app"
ln -s /Applications "$STAGE/Applications"
cat > "$STAGE/Read me first.txt" <<'TXT'
TabletDeck

1. Drag TabletDeck onto Applications. It has to run from there.

2. Open it from Applications. TabletDeck isn't signed with an Apple
   certificate, so macOS says it can't check it for malicious software.
   Click Done, then open System Settings > Privacy & Security, scroll
   down and click Open Anyway next to the message about TabletDeck.

3. On first launch it asks how this Mac should use TabletDeck: as the
   hub (tablets and your other computers connect to it) or as an agent
   of a hub on another computer.

The full guide: https://github.com/Eguerraa/TabletDeck/blob/main/docs/install.md
TXT
# The app's icon on the mounted disk too.
if [ -f "$APP/Contents/Resources/TabletDeck.icns" ]; then
  cp "$APP/Contents/Resources/TabletDeck.icns" "$STAGE/.VolumeIcon.icns"
fi

# A writable image first, to mark the custom volume icon, then the compressed one.
hdiutil create -quiet -volname TabletDeck -srcfolder "$STAGE" -fs HFS+ -format UDRW "$TMP/rw.dmg"
if [ -f "$STAGE/.VolumeIcon.icns" ]; then
  MNT="$TMP/mnt"; mkdir "$MNT"
  hdiutil attach -quiet -nobrowse -noautoopen -mountpoint "$MNT" "$TMP/rw.dmg"
  SetFile -a C "$MNT" 2>/dev/null || xattr -wx com.apple.FinderInfo \
    "0000000000000000040000000000000000000000000000000000000000000000" "$MNT"
  hdiutil detach -quiet "$MNT"
fi
rm -f "$OUT"
hdiutil convert -quiet "$TMP/rw.dmg" -format UDZO -imagekey zlib-level=9 -o "$OUT"
echo "Built $OUT"
