# Orbital Agent

**Your laptop, controlled by your words.** Orbital Agent is a lightweight
desktop assistant for Windows (macOS and Android builds in development)
that sees your screen, moves the cursor visibly, clicks, types, scrolls
and searches — exactly as you instruct, by chat or voice, in English,
Bangla, or roman Bangla.

## Download

Get the latest Windows installer from
[Releases](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest)
or the [official website](https://khalidhasanbhuiyan.github.io/).
Updates install themselves from inside the app (Settings → Update).

## Features

- **Visible manual control** — the companion cursor flies to the target,
  scrolls and searches in front of you, then verifies by screenshot.
- **Orbital Brain** — a built-in offline brain (no API key, no setup)
  that understands commands vs normal chat. Brain Update delivers the
  latest model in one click.
- **Bring your own brain** — connect Muse, ChatGPT, Claude, Gemini,
  OpenRouter free models, or a local LLM (GGUF). Only the selected
  brain runs.
- **Voice & Live call** — talk naturally, interrupt anytime, live
  transcript first, then action.
- **Liquid Glass theme** — light, dark and system, with a smooth
  sliding highlight that follows your cursor. Lightweight by design.
- **Any-file upload** — photo, video, documents; the selected brain
  acts on the file exactly as instructed, with percentage progress.
- **Safe Mode** — on: permission asked for risky actions with a minimal
  card. Off: ordinary work never asks.
- **Permanent connection** — connect once, stay connected until you
  disconnect. Pause stops work instantly without disconnecting.
- **English / Bangla** — full UI in either language.

## Build from source

Requirements: Go 1.22+.

```bash
go build -o orbital-agent .
```

Windows release build: see `build.sh`. macOS: `macos/build-mac.sh`.

## Tech

Go backend (single small executable) + HTML/CSS/JavaScript UI in
WebView2 + llama.cpp engine for local models. No Electron, no heavy
runtime.

## License

[MIT](LICENSE) © Khalid Hasan

Third-party notices: see the `NOTICE-*.txt` files.
