# Local LLM model persistence (v7.7)

A model downloaded once must never need downloading again just
because Orbital was updated, uninstalled, or reinstalled.

## Where things live (Windows)

| What | Path | Deleted by uninstall? |
| --- | --- | --- |
| Installed app | `%LocalAppData%\Programs\OrbitalAgent` | Yes (only this) |
| Downloaded models | `%LocalAppData%\Orbital\models\*.gguf` | **No** |
| llama.cpp engine | `%LocalAppData%\Orbital\engine` | **No** |
| Settings incl. selected model (`llmModelFile`) | `%APPDATA%\OrbitalAgent\config.json` | **No** |

Models/engine/settings are removed only when the user explicitly
chooses it: `Uninstall.exe /UNINSTALL /REMOVEDATA`, or answering
Yes to the uninstaller's separate delete-data question (which
defaults to No). The installer also refuses an install folder that
overlaps the data folders, so the uninstaller's recursive delete
can never wipe models by accident. See `installer/logic.go`
(`ProtectedDataDirs`, `UninstallPlan`).

## Startup auto-detect (`persist.go: EnsureDiscovered`)

Runs on first manager use (brain selector / status / first chat):

1. Config-selected model present + valid GGUF (catalog files must
   also match catalog size) → kept selected. Nothing to do.
2. Else a valid model already in `%LocalAppData%\Orbital\models`
   → auto-selected and persisted to config (fresh config after
   reinstall: no re-download, no manual re-pick).
3. Else a valid model in a legacy location → **copied** (source
   left untouched) into the canonical models dir in the
   background, validated, then selected. Legacy locations:
   `%APPDATA%\Orbital\models`, `%APPDATA%\OrbitalAgent\models`,
   `%LocalAppData%\OrbitalAgent\models`,
   `%LocalAppData%\Programs\OrbitalAgent\models` (install dir),
   `<exe dir>\models`, `%USERPROFILE%\Documents\Orbital\models`,
   `%USERPROFILE%\Documents\OrbitalAgent\models`. Only these
   Orbital-owned folders are scanned, never whole user folders.
4. Else a legacy `*.gguf.part` for a catalog/selected model is
   copied in so Download **resumes** it.
5. A file using a catalog file name must match the catalog size
   exactly (rename a same-named custom model). Corrupt/truncated
   files are never adopted and never deleted
   by discovery; they list as `valid:false` and the brain
   selector says damaged instead of claiming "ready".

## Loading / idle RAM

Discovery and selection never load weights. The model loads:

- on first chat (`ensureLoaded`), or
- via `Preload()` from the brain selector **only when the Local
  LLM brain is the selected brain** (auto-load after
  install/startup in that case; once per model per process, so
  idle-unload is not undone by selector polling).

## Partial downloads

`*.gguf.part` in the models dir resumes with an HTTP `Range`
request (server `Content-Range` is verified; a server that
ignores Range restarts cleanly). A complete `.part` (crash before
rename) is hash/GGUF-verified and installed with no network.
Only an oversized or non-GGUF-magic `.part` is discarded. The
GPU-engine zip download resumes the same way.
