#!/usr/bin/env bash
# Build Orbital for MacBook: universal Go backend + (on a Mac) Swift pill shell.
# On Linux: cross-builds universal backend ONLY. The zip's
# Contents/Helpers is EMPTY and there is no prebuilt OrbitalShell:
# helper+shell compile on first launch via swiftc into
# ~/Library/Application Support (never inside the bundle, so the
# signature seal is never broken at runtime).
# On a Mac (local dev build, no paid Apple Developer account):
# helper+shell are packaged into the bundle and the whole bundle is
# ad-hoc signed locally with the bundle identifier. That is NOT
# Developer ID signing and NOT notarization; Gatekeeper still
# needs right-click > Open once, and TCC permission persistence
# across updates is not guaranteed.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$HOME/workspace/tools/go/bin:$PATH"
VERSION="7.22.0"
RELAY="${ORBITAL_RELAY_URL:-https://orbital-relay.awsafahsan770.workers.dev}"
mkdir -p dist-mac
for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X orbital-agent/internal/config.DefaultRelayURL=$RELAY" \
    -o "dist-mac/orbital-agent-darwin-$arch" .
done
python3 macos/make-universal.py dist-mac/orbital-agent-darwin-arm64 dist-mac/orbital-agent-darwin-amd64 dist-mac/orbital-agent-darwin-universal
chmod +x dist-mac/orbital-agent-darwin-*
APP="dist-mac/Orbital.app"
rm -rf "$APP"; mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$APP/Contents/Helpers"
cp dist-mac/orbital-agent-darwin-universal "$APP/Contents/MacOS/Orbital"
cp macos/OrbitalShell.swift "$APP/Contents/Resources/"
cp internal/system/orbital_capture.swift "$APP/Contents/Resources/OrbitalCapture.swift"
sed "s/__VERSION__/$VERSION/g" macos/Info.plist > "$APP/Contents/Info.plist"
if [ "$(uname)" = "Darwin" ] && command -v swiftc >/dev/null; then
  # Minimum macOS 14.0 honestly: ScreenCaptureKit capture
  # (SCShareableContent.current / SCScreenshotManager) needs it;
  # macOS 12/13 are NOT supported. Helper+shell are built for
  # BOTH arches with explicit targets and lipo'd universal, same
  # target the runtime compile uses.
  for arch in arm64 x86_64; do
    swiftc -O -target "$arch-apple-macos14.0" -o "dist-mac/OrbitalShell-$arch" macos/OrbitalShell.swift -framework AppKit -framework WebKit
    swiftc -O -target "$arch-apple-macos14.0" -o "dist-mac/OrbitalCapture-$arch" internal/system/orbital_capture.swift -framework CoreGraphics -framework ApplicationServices -framework AVFoundation -framework ImageIO -framework ScreenCaptureKit
  done
  lipo -create dist-mac/OrbitalShell-arm64 dist-mac/OrbitalShell-x86_64 -output "$APP/Contents/MacOS/OrbitalShell"
  lipo -create dist-mac/OrbitalCapture-arm64 dist-mac/OrbitalCapture-x86_64 -output "$APP/Contents/Helpers/OrbitalCapture"
  rm -f dist-mac/OrbitalShell-arm64 dist-mac/OrbitalShell-x86_64 dist-mac/OrbitalCapture-arm64 dist-mac/OrbitalCapture-x86_64
  chmod +x "$APP/Contents/Helpers/OrbitalCapture" "$APP/Contents/MacOS/OrbitalShell"
  lipo -info "$APP/Contents/Helpers/OrbitalCapture" "$APP/Contents/MacOS/OrbitalShell"
  # Local ad-hoc signing (no Developer ID, no notarization):
  # sign nested code first, then the bundle WITHOUT --deep.
  # Identifier is only a name; default cdhash designated
  # requirement, NOT weakened to identifier-only. This is NOT
  # a stable TCC identity: macOS may ask for permissions again
  # after an update. Stable identity needs Developer ID +
  # notarization.
  for bin in "$APP/Contents/Helpers/OrbitalCapture" "$APP/Contents/MacOS/OrbitalShell"; do
    codesign --force --sign - --identifier io.github.khalidhasanbhuiyan.orbital-agent "$bin"
  done
  codesign --force --sign - --identifier io.github.khalidhasanbhuiyan.orbital-agent "$APP"
  codesign --verify --deep --strict "$APP"
  echo "Local ad-hoc signed bundle OK. Verify anytime:"
  echo "  codesign --verify --deep --strict /Applications/Orbital.app"
  echo "  codesign -dv /Applications/Orbital.app  # Identifier + adhoc, TeamIdentifier not set"
else
  echo "NOTE: Linux build - Contents/Helpers is empty, no prebuilt"
  echo "OrbitalShell/OrbitalCapture, bundle unsigned. Helper+shell"
  echo "compile on first launch into Application Support."
fi
(cd dist-mac && zip -qr OrbitalMac-v$VERSION.zip Orbital.app && { if command -v sha256sum >/dev/null; then sha256sum orbital-agent-darwin-universal OrbitalMac-v$VERSION.zip; else shasum -a 256 orbital-agent-darwin-universal OrbitalMac-v$VERSION.zip; fi; } > SHA256SUMS-mac.txt)
ls -lh dist-mac/
