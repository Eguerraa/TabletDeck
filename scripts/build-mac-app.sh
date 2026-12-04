#!/bin/bash
# Build TabletDeck.app (the desktop admin app) and install it in /Applications.
#   scripts/build-mac-app.sh            build into dist/ and install
#   scripts/build-mac-app.sh --no-install
set -euo pipefail
export PATH="/opt/homebrew/bin:/usr/local/go/bin:$PATH"
DIR="$(cd "$(dirname "$0")/.." && pwd)"
APP="$DIR/dist/TabletDeck.app"
VERSION="$(git -C "$DIR" describe --tags --always 2>/dev/null || echo 0.1.0)"

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
(cd "$DIR" && CGO_ENABLED=1 go build -ldflags "-s -w" -o "$APP/Contents/MacOS/TabletDeck" ./cmd/tabletdeck-admin)

# Icon: render the SVG once at 1024 px, then scale into an .iconset.
TMP="$(mktemp -d)"
qlmanage -t -s 1024 -o "$TMP" "$DIR/web/surface/icon.svg" >/dev/null 2>&1
SRC="$TMP/icon.svg.png"
ICONSET="$TMP/TabletDeck.iconset"; mkdir -p "$ICONSET"
for s in 16 32 128 256 512; do
  sips -z $s $s "$SRC" --out "$ICONSET/icon_${s}x${s}.png" >/dev/null
  sips -z $((s*2)) $((s*2)) "$SRC" --out "$ICONSET/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$ICONSET" -o "$APP/Contents/Resources/TabletDeck.icns"
rm -rf "$TMP"

cat > "$APP/Contents/Info.plist" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>TabletDeck</string>
  <key>CFBundleDisplayName</key><string>TabletDeck</string>
  <key>CFBundleIdentifier</key><string>local.tabletdeck.admin</string>
  <key>CFBundleExecutable</key><string>TabletDeck</string>
  <key>CFBundleIconFile</key><string>TabletDeck</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$VERSION</string>
  <key>CFBundleVersion</key><string>$VERSION</string>
  <key>LSMinimumSystemVersion</key><string>12.0</string>
  <key>NSHighResolutionCapable</key><true/>
  <!-- the admin page is plain HTTP on 127.0.0.1 -->
  <key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
PL

"$DIR/scripts/sign.sh" "$APP" local.tabletdeck.admin
echo "Built $APP"

if [ "${1:-}" != "--no-install" ]; then
  pkill -f '/Applications/TabletDeck.app/Contents/MacOS/TabletDeck' 2>/dev/null || true
  rm -rf /Applications/TabletDeck.app
  cp -R "$APP" /Applications/
  echo "Installed /Applications/TabletDeck.app"

  # Menu bar item at login (window stays closed until you open it).
  LABEL=com.local.tabletdeck.menubar
  PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
  cat > "$PLIST" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key><array>
    <string>/usr/bin/open</string><string>-g</string><string>-a</string><string>/Applications/TabletDeck.app</string>
    <string>--args</string><string>--background</string>
  </array>
  <key>RunAtLoad</key><true/>
</dict></plist>
PL
  launchctl bootout "gui/$(id -u)/$LABEL" 2>/dev/null || true
  sleep 0.5
  launchctl bootstrap "gui/$(id -u)" "$PLIST"
  echo "Menu bar item starts at login (remove: launchctl bootout gui/\$(id -u)/$LABEL && rm $PLIST)"
fi
