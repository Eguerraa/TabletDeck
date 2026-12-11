#!/bin/bash
# Install / remove a LaunchAgent so the TabletDeck Go hub starts at login and restarts if it stops.
#   scripts/autostart.sh install     build bin/tabletdeck and start it at login
#   scripts/autostart.sh uninstall
#   scripts/autostart.sh logs
set -euo pipefail
LABEL="com.local.tabletdeck"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
DIR="$(cd "$(dirname "$0")/.." && pwd)"
BIN="$DIR/bin/tabletdeck"
DATA="$HOME/Library/Application Support/tabletdeck"
LOG="$DATA/hub.log"

case "${1:-}" in
  install)
    export PATH="/opt/homebrew/bin:/usr/local/go/bin:$PATH"
    if ! command -v go >/dev/null 2>&1; then
      echo "Building from source needs Go, and it isn't installed. Install it from https://go.dev/dl/ (or: brew install go) and run this again." >&2
      echo "To skip building, download the ready-made Mac app (TabletDeck-<version>-macos.dmg) from https://github.com/Eguerraa/TabletDeck/releases instead." >&2
      exit 1
    fi
    if ! xcode-select -p >/dev/null 2>&1; then
      echo "Building from source needs the Xcode command line tools. Run: xcode-select --install, then run this again." >&2
      echo "Or download the ready-made Mac app from https://github.com/Eguerraa/TabletDeck/releases instead." >&2
      exit 1
    fi
    # The embedded Info.plist holds the reasons macOS shows when asking for Calendar and Automation access.
    (cd "$DIR" && go build -ldflags "-linkmode=external -extldflags '-Wl,-sectcreate,__TEXT,__info_plist,$DIR/scripts/hub-Info.plist'" -o "$BIN" ./cmd/tabletdeck)
    "$DIR/scripts/sign.sh" "$BIN" local.tabletdeck.hub
    # Window mirroring helper (ScreenCaptureKit); optional, so a failed Swift build doesn't stop the hub.
    if swiftc -O -swift-version 5 -target "$(uname -m)-apple-macos14" -import-objc-header "$DIR/helpers/mirror/VirtualDisplay.h" "$DIR/helpers/mirror/main.swift" -o "$DIR/bin/tabletdeck-mirror" 2>/dev/null; then
      "$DIR/scripts/sign.sh" "$DIR/bin/tabletdeck-mirror" local.tabletdeck.mirror
    else
      echo "Mirroring helper not built (needs the Xcode command line tools, macOS 14+)."
    fi
    # Calendar helper (EventKit) for the home screen; optional like the mirroring helper.
    if swiftc -O -swift-version 5 -target "$(uname -m)-apple-macos14" "$DIR/helpers/calendar/main.swift" -o "$DIR/bin/tabletdeck-calendar" \
        -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __info_plist -Xlinker "$DIR/helpers/calendar/Info.plist" 2>/dev/null; then
      "$DIR/scripts/sign.sh" "$DIR/bin/tabletdeck-calendar" local.tabletdeck.calendar
    else
      echo "Calendar helper not built (needs the Xcode command line tools, macOS 14+)."
    fi
    mkdir -p "$DATA" "$HOME/Library/LaunchAgents"
    cat > "$PLIST" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key><array>
    <string>$BIN</string><string>hub</string>
    <string>--config</string><string>$DIR/hub.json</string>
    <string>--data</string><string>$DATA</string>
  </array>
  <key>WorkingDirectory</key><string>$DIR</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>$LOG</string>
  <key>StandardErrorPath</key><string>$LOG</string>
</dict></plist>
PL
    launchctl bootout "gui/$(id -u)/$LABEL" 2>/dev/null || true
    # bootout returns before the old job is fully gone; wait so bootstrap doesn't fail with error 5
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      launchctl print "gui/$(id -u)/$LABEL" >/dev/null 2>&1 || break
      sleep 0.5
    done
    launchctl bootstrap "gui/$(id -u)" "$PLIST"
    sleep 1
    echo "Installed. Open the admin page with: $BIN admin --open"
    echo "Log: $LOG"
    ;;
  uninstall)
    launchctl bootout "gui/$(id -u)/$LABEL" 2>/dev/null || true
    rm -f "$PLIST"; echo "Removed."
    ;;
  logs) tail -n 50 -f "$LOG" ;;
  *) echo "usage: $0 install|uninstall|logs"; exit 1 ;;
esac
