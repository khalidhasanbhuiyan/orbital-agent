#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p dist
VERSION="7.28.18"
# v7.12: permanent relay is live (healthz orbital-relay-ok); bake as default, tunnel fallback remains.
ORBITAL_RELAY_URL="${ORBITAL_RELAY_URL:-https://orbital-relay.awsafahsan770.workers.dev}"
export ORBITAL_RELAY_URL
if command -v rsrc >/dev/null 2>&1; then
  rsrc -manifest orbital.manifest -ico icon.ico -o resource_windows_amd64.syso
fi
# ONE universal Windows exe only (x64; auto-adapts feed/voice by RAM/battery).
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -H=windowsgui${ORBITAL_RELAY_URL:+ -X orbital-agent/internal/config.DefaultRelayURL=$ORBITAL_RELAY_URL}" -o "dist/OrbitalAgent-v${VERSION%.*}.exe" .
# Canonical asset name: old versions' updaters look for OrbitalAgent.exe first.
cp "dist/OrbitalAgent-v${VERSION%.*}.exe" dist/OrbitalAgent.exe
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w" -o dist/orbital-agent-linux .
# v7.2 proper installer: OrbitalSetup.exe embeds the portable exe,
# installs per-user to LocalAppData\Programs\OrbitalAgent with
# Start Menu/Desktop shortcuts, autostart option, uninstaller.
cp dist/OrbitalAgent.exe installer/payload.bin
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -H=windowsgui" -o "dist/OrbitalSetup-v${VERSION%.*}.exe" ./installer
cp "dist/OrbitalSetup-v${VERSION%.*}.exe" dist/OrbitalSetup.exe
printf 'ORBITAL-PAYLOAD-PLACEHOLDER build.sh replaces this with OrbitalAgent.exe\n' > installer/payload.bin
(cd dist && sha256sum OrbitalAgent.exe "OrbitalAgent-v${VERSION%.*}.exe" OrbitalSetup.exe "OrbitalSetup-v${VERSION%.*}.exe" > SHA256SUMS)
# update.json manifest (primary update channel): version/asset/size/sha256.
SIZE=$(stat -c%s dist/OrbitalAgent.exe)
SHA=$(sha256sum dist/OrbitalAgent.exe | cut -d' ' -f1)
printf '{"version":"%s","asset":"OrbitalAgent.exe","size":%s,"sha256":"%s","notes":"Orbital v%s"}\n' \
  "$VERSION" "$SIZE" "$SHA" "$VERSION" > dist/update.json
ls -lh dist/
