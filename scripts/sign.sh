#!/bin/bash
# sign.sh <path> <identifier> [--shallow]
#   --shallow  sign only the bundle itself, keeping the signatures of programs already signed inside it
# Signs with a stable identity so macOS keeps privacy permissions (Accessibility) across rebuilds.
# Uses $TABLETDECK_SIGN_ID if set, else the first valid code-signing identity in the keychain
# (a free "Apple Development" certificate from Xcode works), else falls back to ad-hoc.
set -euo pipefail
TARGET="$1"; IDENT="$2"; DEEP="--deep"; [ "${3:-}" = --shallow ] && DEEP=""
ID="${TABLETDECK_SIGN_ID:-}"
if [ -z "$ID" ]; then
  ID="$(security find-identity -v -p codesigning 2>/dev/null | awk 'NR==1 && $2 ~ /^[0-9A-F]{40}$/ {print $2}')"
fi
if [ -n "$ID" ]; then
  codesign --force $DEEP --timestamp=none -s "$ID" --identifier "$IDENT" "$TARGET"
  echo "Signed $TARGET with $(security find-identity -v -p codesigning | grep "$ID" | sed 's/.*"\(.*\)"/\1/' | cut -d: -f1)"
else
  codesign --force $DEEP -s - --identifier "$IDENT" "$TARGET"
  echo "Signed $TARGET ad-hoc (permissions will reset on rebuild; set TABLETDECK_SIGN_ID to fix)"
fi
