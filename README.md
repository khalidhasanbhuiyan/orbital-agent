<p align="center"><img src="screenshots/orbital-panel.png" alt="Orbital Agent — your laptop, controlled by your words" width="860"></p>

# Orbital Agent — open-source desktop agent for Windows

**Your laptop, controlled by your words.** Orbital Agent is a free, lightweight AI desktop agent for Windows. Tell it what to do by chat or voice — in English, Bangla, or roman Bangla — and it sees your screen, moves the cursor visibly, clicks, types, scrolls and searches in front of you, then verifies the result.

**[Download](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest)** · [Website](https://khalidhasanbhuiyan.github.io/orbital-agent/) · [Quick start](#quick-start) · [Compare](#orbital-vs-skydive-style-agents) · [FAQ](#faq) · [Contributing](CONTRIBUTING.md)

[![Release](https://img.shields.io/github/v/release/khalidhasanbhuiyan/orbital-agent?label=download&color=2768ed)](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-17604d)](LICENSE)
[![Stars](https://img.shields.io/github/stars/khalidhasanbhuiyan/orbital-agent?style=social)](https://github.com/khalidhasanbhuiyan/orbital-agent/stargazers)

## Download

| Platform | Download | First launch |
|---|---|---|
| **Windows** | [**OrbitalSetup.exe**](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest) · [portable exe](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest) | Run Setup once. Updates install themselves from inside the app (Settings → Update). |
| macOS | In development | — |
| Android | In development | — |

No account and no API key needed to start: the built-in **Orbital Brain** works offline. Brain Update delivers the latest model in one click.

## Quick start

1. Install and open Orbital. A cute orb and a full chat window greet you.
2. Try: `open downloads`, then `downloads theke business plan file khuje ber kore dao` — watch the cursor fly to the search box, type, scroll, and bring the file in front of you.
3. Press the microphone and just talk. You see the live transcript first, then the action. Talk over it anytime to interrupt.
4. Want a stronger brain? Pick Muse, ChatGPT, Claude, Gemini, OpenRouter free models, or a local LLM (GGUF) in the brain selector. Only the selected brain runs.

## Features

- **Visible manual control** — the companion cursor flies to the target, scrolls and searches in front of you, then verifies by screenshot. No invisible shortcuts for manual work.
- **Orbital Brain** — built-in offline brain, no API key, no setup. Understands commands vs normal chat, English / Bangla / roman Bangla.
- **Bring your own brain** — Muse, ChatGPT, Claude, Gemini, OpenRouter, local GGUF models.
- **Voice & Live call** — natural talk, interrupt anytime, live transcript first.
- **Liquid Glass theme** — light, dark and system, smooth sliding highlight that follows your cursor. Lightweight by design (Go + WebView2, no Electron).
- **Any-file upload** — photo, video, documents; the selected brain acts exactly as instructed, with percentage progress.
- **Safe Mode** — on: permission asked for risky actions with a minimal card. Off: ordinary work never asks.
- **Permanent connection** — connect once, stay connected until you disconnect. Pause stops work instantly without disconnecting.
- **Guide, show-numbers, workflows, Doctor check** — point at controls, click by number, save repeat tasks, check your setup.

<p align="center">
<img src="screenshots/orbital-ask.png" alt="Ask Orbital" width="420">
<img src="screenshots/orbital-listening.png" alt="Orbital listening" width="420">
</p>

## Orbital vs Skydive-style agents

| | Orbital Agent | Typical Skydive-style agent |
|---|---|---|
| Platform | Windows first (Mac/Android in development) | Often Mac only |
| Built-in brain | Yes — offline, free, no API key | Usually bring your own key/subscription |
| Language | English + Bangla + roman Bangla, full UI | English first |
| Manual work | Visibly moves cursor, scrolls, searches | Often invisible API/shortcut actions |
| Weight | Go + WebView2, single small exe | Electron, heavy runtime |
| Price | Free and open source (MIT) | Subscription |

## FAQ

**Is it free?** Yes. The app and Orbital Brain are free. Optional cloud brains follow their own pricing; free models are marked.

**Does it need an API key?** No. Orbital Brain works offline with zero setup.

**Which languages?** English and Bangla UI; understands English, Bangla script and roman Bangla.

**Is my screen private?** Orbital only looks when you ask it to work. Safe Mode asks before risky actions. Learning logs are anonymized and can be turned off in Settings.

**How do updates work?** One Update button checks both Orbital and Brain. Verified downloads install themselves.

## Build from source

Requirements: Go 1.22+.

```bash
go build -o orbital-agent .
```

Windows release build: see `build.sh`. macOS: `macos/build-mac.sh`.

## Tech

Go backend (single small executable) + HTML/CSS/JavaScript UI in WebView2 + llama.cpp engine for local models. No Electron, no heavy runtime.

## Contributing

Issues, ideas and pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md), [ROADMAP.md](ROADMAP.md) and [SECURITY.md](SECURITY.md). If Orbital helps you, a ⭐ star helps other people find it.

## License

[MIT](LICENSE) © Khalid Hasan. Third-party notices: see the `NOTICE-*.txt` files.
