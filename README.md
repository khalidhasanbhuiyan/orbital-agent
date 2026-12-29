<p align="center"><img src="screenshots/orbital-panel.png" alt="Orbital Agent on Windows" width="860"></p>

# Orbital Agent

Orbital is a Windows app I built so I can tell my laptop what to do,
by typing or talking, in English, Bangla or roman Bangla. It moves
the cursor where you can see it, clicks, types and scrolls, then
checks the result with a screenshot.

Most desktop agents like this are Mac-only, or they want your API key
before they do anything. I use Windows and didn't want that, so
Orbital comes with its own offline brain and works with no account
and no key. If you want a stronger model, you can connect one.

**[Download](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest)** · [Website](https://khalidhasanbhuiyan.github.io/orbital-agent/) · [Quick start](#quick-start) · [FAQ](#faq) · [Contributing](CONTRIBUTING.md)

[![Release](https://img.shields.io/github/v/release/khalidhasanbhuiyan/orbital-agent?label=download&color=2768ed)](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-17604d)](LICENSE)
[![Stars](https://img.shields.io/github/stars/khalidhasanbhuiyan/orbital-agent?style=social)](https://github.com/khalidhasanbhuiyan/orbital-agent/stargazers)

## Download

| Platform | Download | First launch |
|---|---|---|
| **Windows** | [**OrbitalSetup.exe**](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest), or the portable exe from the same release | Run Setup once. After that, updates install from inside the app (Settings, then Update). |
| macOS | Still in development | A friend is testing it on his MacBook. |
| Android | Still in development | |

Windows may warn you on first run because the installer isn't signed
yet. That is on the roadmap; signing certificates cost money.

## Quick start

1. Install and open Orbital. You'll see a small orb and a chat window.
2. Try `open downloads`. Then try
   `downloads theke business plan file khuje ber kore dao` and watch
   it go to the search box, type, scroll, and bring the file up.
3. Or press the microphone and just talk. You see the transcript
   first, then the action. You can talk over it to interrupt.
4. Want a different brain? Pick Muse, ChatGPT, Claude, Gemini, an
   OpenRouter model, or a local GGUF model in the brain selector.
   Only the one you picked runs.

## What it can do

Manual work is visible. When you ask Orbital to find something, the
cursor goes there, scrolls and searches in front of you. It doesn't
take invisible shortcuts for that kind of task.

- **Orbital Brain** is built in and works offline. It knows the
  difference between normal chat and a command, so talking to it
  doesn't trigger actions by accident.
- **Other brains** if you want them: Muse, ChatGPT, Claude, Gemini,
  OpenRouter, or your own local model.
- **Voice** with a live transcript. Interrupt it any time.
- **Liquid Glass theme**, light, dark or following Windows. It's
  Go + WebView2, not Electron, so the exe stays small.
- **File upload**: photo, video, documents. Orbital does what you
  told it to do with the file and shows progress as a percentage.
- **Safe Mode**: on, it asks before anything risky. Off, ordinary
  work just gets done without asking.
- **Connection stays up.** Connect once and it stays connected until
  you disconnect. Pause stops the current work without disconnecting.
- Guide mode points at controls instead of clicking them. There is
  also click-by-number, saved workflows for repeat tasks, and a
  Doctor check for your setup.

<p align="center">
<img src="screenshots/orbital-ask.png" alt="Asking Orbital to do something" width="420">
<img src="screenshots/orbital-listening.png" alt="Orbital listening" width="420">
</p>

## FAQ

**Is it free?**
Yes. The app and Orbital Brain are free. If you connect a cloud
model, that provider's pricing applies. Free models are marked.

**Do I need an API key?**
No. Orbital Brain runs on your machine. Keys are only for the
optional cloud brains.

**Which languages?**
The interface is English or Bangla. It understands English, Bangla
script and roman Bangla.

**Is my screen private?**
Orbital takes screenshots while it's working on something you asked
for. It doesn't watch in the background. Learning logs are on by
default, contain only command text and the result, and can be turned
off in Settings. More in [SECURITY.md](SECURITY.md).

**How do updates work?**
One Update button checks both the app and the Brain and installs
what's new.

## Build from source

You need Go 1.22 or newer.

```bash
go build -o orbital-agent .
```

For the Windows release build, see `build.sh`. The Mac build script
is in `macos/build-mac.sh`, though the Mac version is not finished.

The backend is Go, the interface is HTML/CSS/JavaScript in WebView2,
and local models run on llama.cpp.

## Contributing

Bug reports are the most useful thing right now. See
[CONTRIBUTING.md](CONTRIBUTING.md) and [ROADMAP.md](ROADMAP.md).
A star helps other people find the project, too.

## License

[MIT](LICENSE), © Khalid Hasan. Third-party notices are in the
`NOTICE-*.txt` files.
