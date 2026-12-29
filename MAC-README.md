# Orbital for MacBook (v7.21.12 — Safin Mac version)

Same brain, same pill/orb UI, voice, Connect Muse (relay), Brain Update,
AI Connect (OpenRouter, Gemini Helium/Carbon/Neon/Hydrogen/3.8 Flash/
3.5 Flash-Lite, Hugging Face, Local LLM), Safe Mode — native macOS.

## Install
1. Download `OrbitalMac-v7.21.12.zip`, unzip, drag `Orbital.app` to
   **Applications** first (do not run it from Downloads).
2. First open: right-click Orbital > Open (unsigned build, Gatekeeper).
   If blocked: System Settings > Privacy & Security > Open Anyway.
3. Grant when asked: **Accessibility** (click/type/hotkey),
   **Screen Recording** (Live screen — quit and reopen Orbital once
   after allowing), **Microphone** (voice), **Automation** (app control).
   Settings inside Orbital shows each permission with an
   Open System Settings button and Re-check. A denied permission
   turns off only that feature; chat/brain keep working.

## Notes / honest limits
- Packaged Mac zip (helper in Contents/Helpers, shell in Contents/MacOS, ad-hoc signed and verified) is built by the GitHub Actions macOS workflow in .github/workflows/build-mac.yml. A Linux-built zip has empty Helpers and compiles helper+shell on first launch into Application Support instead.
- Universal binary: Apple Silicon (M1-M4) + Intel, macOS 14+ (Sonoma or newer; macOS 12/13 not supported — ScreenCaptureKit capture needs 14+).
- Floating pill = native NSPanel + WKWebView shell, excluded from
  Orbital's own capture, menu-bar icon, no Dock icon.
- Not notarized (no paid Apple Developer account): Gatekeeper
  right-click-Open once. This is a local development build.
  A Mac-built zip packages the capture helper + pill shell and is
  ad-hoc signed locally with the bundle identifier; verify with
  `codesign --verify --deep --strict /Applications/Orbital.app`.
  A Linux-built zip has an empty `Contents/Helpers` and no
  prebuilt shell: both compile on first launch into
  `~/Library/Application Support` (Xcode Command Line Tools
  needed). Orbital never writes inside the signed bundle at
  runtime. Ad-hoc signing is NOT a stable TCC identity (no
  identifier-only designated-requirement weakening): macOS may
  ask for permissions again after an update/recompile, and
  re-approval may be needed. Persistence needs Developer ID
  signing + notarization. Settings diagnostics show identifier,
  signature, CDHash and designated-requirement type.
- Update checks the GitHub release and downloads the Mac universal
  binary (never the Windows .exe), SHA-256 verified, with cancel;
  on failure the previous version keeps running.
- Local LLM engine: uses llama-server from PATH/`ORBITAL_LLAMA_SERVER`
  on Mac; models persist in ~/Library/Application Support.
- Real-Mac verification pending: install/first launch, permissions,
  overlay, update, Gemini/OpenRouter speed on the actual MacBook.
