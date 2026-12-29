# Orbital Agent

**A small floating AI assistant for your computer.**

Orbital lives as a cute pill at the top of your Windows screen. Talk or type
in **English, বাংলা or roman Bangla** and it helps you control apps, windows,
files, the browser and typing — with a built-in offline brain, optional
connected AI brains, and local voice that works without internet.

🌐 **Website:** https://khalidhasanbhuiyan.github.io/orbital-agent/
⬇️ **Latest release:** https://github.com/khalidhasanbhuiyan/orbital-agent/releases/latest

![The floating pill](screenshots/orbital-pill.png)

*Screenshots rendered from the app's actual Liquid Glass UI; sample
entries are illustrative.*

## Download

Current release: **v7.28.13** (Windows).

| Download | Size | Link |
|---|---|---|
| **Orbital Setup** (recommended, permanent install) | 43.4 MB | [OrbitalSetup.exe](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/download/v7.28.13/OrbitalSetup.exe) |
| Orbital portable | 41.4 MB | [OrbitalAgent.exe](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/download/v7.28.13/OrbitalAgent.exe) |
| Orbital Brain v6 (offline brain package, ~1.1 GB GGUF) | ~1.1 GB | [orbital-brain-v6.gguf](https://github.com/khalidhasanbhuiyan/orbital-brain/releases/download/brain-v6.0.0/orbital-brain-v6.gguf) |
| Release notes | — | [v7.28.13 release](https://github.com/khalidhasanbhuiyan/orbital-agent/releases/tag/v7.28.13) |
| Supported Local LLM models | — | [Models page](https://khalidhasanbhuiyan.github.io/orbital-agent/models.html) |

**Requirements:** Windows 10/11 (64-bit). 8 GB RAM is comfortable for the
built-in brain; bigger Local LLM models need more (see the model table).
Internet is needed only for downloads/updates and online brains — the
built-in brain, voice and Local LLM work fully offline.

Mac and Android editions are **in development** — Windows is the current,
supported edition.

---

## How to use

### The pill

Orbital opens as a small floating pill at the top-center of your screen. It
stays on top, moves aside while it works, and can be dragged. Idle, it
shrinks to a tiny corner orb.

- **🎤 Microphone** — tap and speak, or start a live voice call. You see
  *Listening…* with a live waveform and your words appearing as you talk,
  then Orbital acts. Voice calls are interruptible, transcript first.
- **⌨️ Keyboard** — opens **only** the Ask box. Type your request and press
  the **⏎ Enter** button (or the Enter key). Nothing else opens.
- **⌄ Expand** — opens the full panel: chat, Recents sidebar, and grouped
  **Brain / Settings / Update** sections.
- **✕** — hides Orbital (it keeps running quietly; reopen from the tray or
  `Ctrl+Shift+Space`).

![Ask box](screenshots/orbital-ask.png)
![Listening](screenshots/orbital-listening.png)

### Voice: wake word or manual

In **Settings → Voice mode** choose one:

- **Wake** — say **“Orbital”** and it starts listening. You can say the
  whole command at once: *“Orbital, notepad kholo.”* Wake listening runs
  only on your computer, shows a privacy dot, and asks for your consent the
  first time.
- **Manual** — microphone stays fully off until you tap it.

Voice recognition runs locally (offline whisper) with Bangla bias, so
English, বাংলা and roman Bangla commands all work — including **fast Bangla
commands** for everyday actions.

### See and control your computer

- **Guide circle + find-and-show** — Orbital circles the exact button or
  item on your screen so you can see what it found before it acts.
- **Manual GUI control** — works across all brains with a visible cursor:
  click, type, scroll, open apps and windows step by step.
- **Click-by-number** — numbered badges appear on clickable items; say or
  type the number.
- **Observe → act → verify** — multi-step commands check the screen after
  each step, with dual-checks and action receipts.
- **Window / area share** — share just one window or a selected area
  instead of your whole screen.
- **Privacy Lens** — blur sensitive parts of the screen before anything is
  shared with a connected brain.
- **Undo / Replay** — undo the last action, or replay a command.
- **Read-only mode** and **Smart / Ask-every-time modes** — you choose how
  much Orbital may do on its own.
- **Approval cards** — risky actions always ask first (see Safety below).
- **Background pointer restore** — your mouse returns to where it was.
- **Wait / continue** — tell Orbital to pause mid-task and continue later.
- **Orb reactions** — the companion orb reacts while it listens, thinks
  and works.
- **Creative help** — step-by-step help with CapCut editing and graphics
  work, right on your computer.
- **Doctor setup check** — one tap verifies voice, brain and update are
  ready.

### The full panel

![Full panel](screenshots/orbital-panel.png)

- ChatGPT-like **Recents sidebar** (compact mode available), auto-grow
  composer, **streaming replies** with percentage progress.
- **Liquid Glass** theme in **light, dark and system** modes.
- Drag-resize, fullscreen and popup modes.
- Grouped **Brain / Settings / Update** sections, **live RAM view**, and
  pause/connect controls.
- Interface in **English and বাংলা**.

### Choose your brain

Brains are selected manually and exclusively — the header always shows
truthfully which brain is active. Orbital never silently switches brains.

| Brain | What it is |
|---|---|
| **Orbital Brain** | Built-in offline brain (v6, ~1.1 GB GGUF). Fast everyday commands, fully offline, no API key. |
| **Local LLM** | A real open LLM (GGUF) running inside Orbital — see below. Offline, smarter answers and actions. |
| **Muse** | One-click connect + Configure. Any-type file upload; Muse answers and acts as Orbital — and understands all languages. |
| **Codex / Claude Code** | Subscription brain options — plan-only, read-only. |
| **OpenRouter** | Free-model picker for connected online brains. |
| **Other AI** | Connect other providers with your own secure keys. |

### Connect with your Muse AI

1. Tap **Connect** beside the Brain selector.
2. Wait for **Ready** (Orbital sets everything up itself — no PowerShell,
   no copying links by hand).
3. Tap **Copy** and paste the details to Muse in chat.

Then Muse can see and control the computer through Orbital, and questions
you ask in Orbital are answered by Muse in Orbital's personality. Connected with your Muse AI, Orbital understands all languages — speak or type in any language, not only English and Bangla. Your Muse AI is free — other AI brains may need a paid plan or API key. If
something fails, Orbital says what stage failed in plain language, with
**Retry** and **Diagnostics**.

### Stop / Resume

**Stop** halts the current action immediately — including between the steps
of a multi-step command. The same button then becomes **Resume** in the
same place. Nothing resumes silently.

## Safety

Ordinary actions — click, type, open — run smoothly without nagging.
Risky actions **always ask first**: payment, personal data, credentials,
destructive actions, sending messages, and installing software. Read-only
mode and Smart / Ask-every-time modes let you tighten control further.
Questions never execute commands, negation (“don't open…”) does not act,
and ambiguous requests ask instead of guessing.

## 🧠 Orbital Brain v6 — our own brain

The built-in **Orbital Brain** is a compact local model that runs entirely
on your computer as a GGUF file via the bundled llama.cpp engine. It
handles everyday commands offline in English, বাংলা and roman Bangla —
no internet, no API key, nothing leaves your computer.

It is a compact local model, not a frontier cloud AI: for deep reasoning,
use a bigger Local LLM model or a connected brain.

The Brain updates separately from the app: **one-button Update** keeps both
Orbital and the Brain current — resumable, verified downloads that install
themselves, with the previous Brain kept for rollback.

Brain package and releases: https://github.com/khalidhasanbhuiyan/orbital-brain

## Local LLM (GGUF) — real LLM models inside Orbital

Orbital ships with an embedded llama.cpp engine, so standard open LLM
models (`.gguf`) run **inside Orbital** — no Ollama, no third-party
install, no API key, fully offline.

**Settings → Local LLM:**

1. Pick a model from the catalog. Orbital shows the exact size and license
   before you confirm, marks which models fit your RAM, downloads with
   percentage progress (cancel/resume supported), and verifies the
   SHA-256 before installing.
2. Select **Local LLM** in the Brain selector at the top.
3. Chat normally — replies stream in, **Stop** cancels generation, and the
   model unloads itself after idle time to free RAM.

You can also **add your own `.gguf` file** and delete models to free
space. Models survive uninstall/reinstall/app updates — Orbital
auto-detects and loads the selected model, so **no redownload** after
reinstalling.

![Settings panel](screenshots/orbital-settings-llm.png)

### Supported models

All catalog models are Q4_K_M GGUF. You can also download them manually
from Hugging Face and add the file in Orbital:

| Model | Size | RAM needed | License | Link |
|---|---|---|---|---|
| Qwen2.5 0.5B Instruct | 0.5 GB | 2 GB | Apache-2.0 | [Qwen/Qwen2.5-0.5B-Instruct-GGUF](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF) |
| Qwen2.5 1.5B Instruct | 1.1 GB | 4 GB | Apache-2.0 | [Qwen/Qwen2.5-1.5B-Instruct-GGUF](https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF) |
| Qwen2.5 3B Instruct | 2.1 GB | 6 GB | Qwen License | [Qwen/Qwen2.5-3B-Instruct-GGUF](https://huggingface.co/Qwen/Qwen2.5-3B-Instruct-GGUF) |
| Gemma 3 4B Instruct | 2.5 GB | 8 GB | Gemma Terms | [ggml-org/gemma-3-4b-it-GGUF](https://huggingface.co/ggml-org/gemma-3-4b-it-GGUF) |
| Qwen2.5 7B Instruct | 4.7 GB | 10 GB | Apache-2.0 | [bartowski/Qwen2.5-7B-Instruct-GGUF](https://huggingface.co/bartowski/Qwen2.5-7B-Instruct-GGUF) |
| Llama 3.1 8B Instruct | 4.9 GB | 10 GB | Llama 3.1 Community | [bartowski/Meta-Llama-3.1-8B-Instruct-GGUF](https://huggingface.co/bartowski/Meta-Llama-3.1-8B-Instruct-GGUF) |
| Qwen2.5 14B Instruct | 9.0 GB | 16 GB | Apache-2.0 | [bartowski/Qwen2.5-14B-Instruct-GGUF](https://huggingface.co/bartowski/Qwen2.5-14B-Instruct-GGUF) |

When a Local LLM decides to act, it must output a validated action plan —
Orbital checks every step and applies the same approval rules. The model
never runs raw shell commands.

More detail: https://khalidhasanbhuiyan.github.io/orbital-agent/models.html

## Updates

One **Update** button keeps Orbital and the Brain current: it checks,
downloads with percentage progress, verifies, installs itself and
relaunches. Brain updates are resumable and verified, and the previous
Brain is kept for rollback. No raw links or hashes are shown in normal
use.

## Learning

At first run Orbital asks for a learning agreement; the toggle defaults
ON and can be turned off any time. With Learning ON, only **anonymized
command/correction patterns** sync — never your screen, files or
passwords. Correct Orbital (“no, I meant …”) and the correction becomes a
lesson. Learned improvements are analysed weekly and only kept if they
pass evaluation, with rollback if they don't.

## Privacy

- The built-in brain, voice recognition and Local LLM run **on your
  computer**. Nothing is sent anywhere unless you connect an online brain.
- Wake-word listening is opt-in, on-device, with a visible dot; Manual
  mode turns the microphone fully off.
- **Privacy Lens** and window/area share limit what a connected brain can
  see.
- Passwords, payment details and personal information are never recorded
  by Learning.
- Updates and model downloads are SHA-256 verified before installing.

## Troubleshooting

| Problem | What to do |
|---|---|
| SmartScreen warning | **More info → Run anyway** (unsigned app). |
| Muse connect fails | Tap **Retry**; if it still fails, open **Diagnostics** and share the stage shown. Copy the details only after **Ready**. |
| Voice doesn't hear me | Settings → Voice → **Mic test**; check Windows microphone permission; try **Voice repair**. |
| Wake word opens by itself | Switch Voice mode to **Manual**, or turn wake off in Settings. |
| Local LLM is slow | Pick a smaller model that fits your RAM. |
| Wrong brain answered | Check the Brain selector at the top — only the selected brain acts. |
| Orbital disappeared | Press `Ctrl+Shift+Space` or click the tray icon. **Quit Orbital** is in Settings. |
| Not sure what's wrong | Run the **Doctor setup check** in Settings. |

## Honest status

Orbital is **in active development**. The current Windows release is
v7.28.13 with Brain v6; implemented features are covered by automated
tests, and **real-laptop verification is ongoing** (installer
shortcuts/autostart, wake-word accuracy, Local LLM speed, Bangla quality).
Mac and Android editions are in development and are not production
releases yet. The built-in Orbital Brain is a compact local model, not a
frontier cloud AI — for deep reasoning use a bigger Local LLM or a
connected brain.

## License

Orbital Agent is provided as-is. Bundled components keep their own
licenses (llama.cpp — MIT; whisper.cpp — MIT; model licenses are shown in
the app before download).

---

Built by [Md. Khalid Hasan Bhuiyan Shezan](https://github.com/khalidhasanbhuiyan) ·
[Website](https://khalidhasanbhuiyan.github.io/orbital-agent/) ·
[Orbital Brain](https://github.com/khalidhasanbhuiyan/orbital-brain)
