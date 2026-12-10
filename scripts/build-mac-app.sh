#!/bin/bash
# Build TabletDeck.app (the desktop admin app) and install it in /Applications.
#   scripts/build-mac-app.sh             build into dist/ and install
#   scripts/build-mac-app.sh --no-install
#   scripts/build-mac-app.sh --release   self-contained app for a release: the hub and its helpers
#                                        inside the bundle, Apple silicon and Intel, not installed
# The version comes from `git describe`, or from $VERSION when set.
set -euo pipefail
export PATH="/opt/homebrew/bin:/usr/local/go/bin:$PATH"
DIR="$(cd "$(dirname "$0")/.." && pwd)"
APP="$DIR/dist/TabletDeck.app"
VERSION="${VERSION:-$(git -C "$DIR" describe --tags --always 2>/dev/null || echo dev)}"
RELEASE=0; INSTALL=1
for a in "$@"; do
  case "$a" in
    --release) RELEASE=1; INSTALL=0 ;;
    --no-install) INSTALL=0 ;;
    *) echo "unknown option $a"; exit 2 ;;
  esac
done
ARCHS="$(uname -m)"; [ "$RELEASE" = 1 ] && ARCHS="arm64 x86_64"
LDFLAGS="-s -w -X main.version=$VERSION"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT

goarch() { [ "$1" = x86_64 ] && echo amd64 || echo arm64; }

# go_build <arch> <out> <package> [extra ldflags]: cgo build for one architecture
go_build() {
  (cd "$DIR" && GOOS=darwin GOARCH="$(goarch "$1")" CGO_ENABLED=1 CC="clang -arch $1" CXX="clang++ -arch $1" \
    go build -trimpath -ldflags "$LDFLAGS ${4:-}" -o "$2" "$3")
}

# universal <name> <command…>: run the command once per architecture with $ARCH and $OUT set, then lipo
universal() {
  local name="$1"; shift; local parts=()
  for ARCH in $ARCHS; do OUT="$TMP/$name-$ARCH"; "$@"; parts+=("$OUT"); done
  lipo -create "${parts[@]}" -output "$APP/Contents/MacOS/$name"
}

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"

build_admin() { go_build "$ARCH" "$OUT" ./cmd/tabletdeck-admin; }
universal TabletDeck build_admin

if [ "$RELEASE" = 1 ]; then
  # The hub, with an embedded Info.plist holding the reasons macOS shows when asking for Calendar
  # and Automation access, and the two Swift helpers it starts.
  build_hub() { go_build "$ARCH" "$OUT" ./cmd/tabletdeck "-linkmode=external -extldflags '-Wl,-sectcreate,__TEXT,__info_plist,$DIR/scripts/hub-Info.plist'"; }
  build_mirror() { swiftc -O -swift-version 5 -target "$ARCH-apple-macos14" -import-objc-header "$DIR/helpers/mirror/VirtualDisplay.h" "$DIR/helpers/mirror/main.swift" -o "$OUT"; }
  build_calendar() { swiftc -O -swift-version 5 -target "$ARCH-apple-macos14" "$DIR/helpers/calendar/main.swift" -o "$OUT" \
    -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __info_plist -Xlinker "$DIR/helpers/calendar/Info.plist"; }
  # not "tabletdeck": the Mac file system ignores case, and that name is the app's own TabletDeck
  universal tabletdeck-hub build_hub
  universal tabletdeck-mirror build_mirror
  universal tabletdeck-calendar build_calendar
fi

# Icon: packaging/icon-1024.png (web/surface/icon.svg rendered with transparent corners by
# rsvg-convert -w 1024 -h 1024), scaled into an .iconset. Re-render it when the SVG changes.
# Quick Look can't be used for this: it draws the SVG on a white page.
SRC="$DIR/packaging/icon-1024.png"
if [ -f "$SRC" ]; then
  ICONSET="$TMP/TabletDeck.iconset"; mkdir -p "$ICONSET"
  for s in 16 32 128 256 512; do
    sips -z $s $s "$SRC" --out "$ICONSET/icon_${s}x${s}.png" >/dev/null
    sips -z $((s*2)) $((s*2)) "$SRC" --out "$ICONSET/icon_${s}x${s}@2x.png" >/dev/null
  done
  iconutil -c icns "$ICONSET" -o "$APP/Contents/Resources/TabletDeck.icns"
else
  echo "warning: could not render the icon; the app will have the default one"
fi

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
  <key>CFBundleShortVersionString</key><string>${VERSION#v}</string>
  <key>CFBundleVersion</key><string>${VERSION#v}</string>
  <key>LSMinimumSystemVersion</key><string>14.0</string>
  <key>NSHighResolutionCapable</key><true/>
  <!-- the admin page is plain HTTP on 127.0.0.1 -->
  <key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
PL

# Sign the inner programs first, each with its own identifier: macOS ties privacy permissions to them.
if [ "$RELEASE" = 1 ]; then
  "$DIR/scripts/sign.sh" "$APP/Contents/MacOS/tabletdeck-hub" local.tabletdeck.hub
  "$DIR/scripts/sign.sh" "$APP/Contents/MacOS/tabletdeck-mirror" local.tabletdeck.mirror
  "$DIR/scripts/sign.sh" "$APP/Contents/MacOS/tabletdeck-calendar" local.tabletdeck.calendar
fi
if [ "$RELEASE" = 1 ]; then "$DIR/scripts/sign.sh" "$APP" local.tabletdeck.admin --shallow; else "$DIR/scripts/sign.sh" "$APP" local.tabletdeck.admin; fi
echo "Built $APP ($VERSION, $ARCHS)"

if [ "$INSTALL" = 1 ]; then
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
