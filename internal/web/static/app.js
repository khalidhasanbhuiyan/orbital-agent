// Orbital floating pill UI. Same-origin only; never shows raw links/tokens.
// Voice is Skydive-simple: tap orb -> Listening (live waveform), a ~1.2s
// silence pause after speech auto-sends the command, a short spoken reply
// follows. v7.15 Live call: persistent mic, continuous listening, talk
// over Orbital to interrupt (barge-in), every brain answers by voice.
// Dynamic text is always written with textContent (never as markup).
(function () {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const I18N = window.ORBITAL_I18N || { en: {}, bn: {} };
  const WORKING_KEYS = [
    "status_loading", "status_thinking", "status_acting",
    "status_transcribing", "status_connecting", "status_speaking",
    "status_voice_downloading", "status_live_speaking", "status_live_waiting"
  ];

  const state = {
    csrf: "",
    lang: "en",
    theme: "glass",
    config: {
      language: "en", theme: "glass", safeMode: true,
      voiceEnabled: false, useLocalLlm: false,
      actionSpeed: "balanced", customInstructions: "", guideMode: false
    },
    mode: "expanded", // orb | pill | ask | expanded | big (v7.23 big chat window)
    live: false,
    connectState: "stopped", connectCopied: false, connectHint: false, musePaired: false,
 museConnected: false, maximized: false, // connected strip-hide + titlebar state
    voiceReady: false,
    recording: false,
    busy: false,
    voiceSession: false,
 voicePaused: false, // user tapped Voice to pause; no auto-restart
    muted: false,
    pendingVoiceStart: false,
 liveVoice: false, // Live call session
    livePhase: "off", // off|listening|thinking|speaking|waiting
    pendingLiveStart: false,
    statusKey: "status_loading",
    orbState: "thinking",
    stopped: false,
    voiceLang: "auto", // Auto default
    aiProviders: [],
    brainUpdate: null,
    brainSelector: null,
 llm: null, // Local LLM status; fetched only while Brain panel open/downloading
 chatHistoryHidden: false, // - hides history, square shows it (persisted)
 sections: { ai: false, llm: false }, // collapsible, default collapsed
 navPanel: null // sidebar entry that opened the current panel
  };

  let orb = null;
  let toastTimer = null;
  let toastExitTimer = null;
  let voicePollTimer = null;
  let connectPollTimer = null; let connectPollFails = 0;
  let approvalResolver = null;
  let connectConsentResolver = null;
  let retryFn = null;
  let chatAbort = null;
  let chatGen = 0; let attachments = [];
 const museWaiting = {}; // commandId -> {state, ageSec, seenAt} (ONE queue line, no bubbles)
  let speakAudio = null;
  let speakFinish = null;
  let startingRecording = false;
  let lastAudioBase64 = "";
  let voiceDownloadCancelledByUser = false;
  let customInstructionsTimer = null;
  let lastEscAt = 0;
  let suppressClickUntil = 0;
 // voice echo gate + native/UI sync + hard mic stop.
  let speaking = false;
  let lastSpokenText = "";
  let lastSpeakEndedAt = 0;
 let voiceGen = 0; // bumped on stop; invalidates pending getUserMedia
  let seenStopSeq = null;
 let seenCloseSeq = null; // Alt+F4 gate requests
  let lastLocalModeAt = 0;
  let uiSyncTimer = null;
  let uiSyncInflight = false;
  let connectInflight = false;
  let voiceInflight = false;
 let approvalQueue = []; // FIFO of {approvalId, description, target}
  let approvalShowingId = "";
  let speakGen = 0;
 // Live Voice globals (engine below, after voice section).
  let liveSpeakGen = 0, liveSpeakQueue = [], liveSpeaking = false;
  let liveQueuedSentences = new Set();
  let liveWaitingMuseId = "", liveSupersededMuse = new Set();
  let livePendingMuseSpeak = "";
  let transcribeGen = 0;
  let bootStarted = false;

 // ---------- helpers ----------

  function t(key, vars) {
    const dict = I18N[state.lang] || I18N.en;
    let s = dict[key] || I18N.en[key] || key;
    if (vars) {
      Object.keys(vars).forEach((k) => {
        s = s.split("{" + k + "}").join(String(vars[k]));
      });
    }
    return s;
  }

 // Defensive cleanup: never let a web address or long secret-looking
 // string reach the screen.
 // backend messages come in EN + BN pairs; show ONLY the
 // selected UI language (English default, Bangla when selected).
  function pickMsg(obj) {
    if (!obj || typeof obj !== "object") return "";
    const bn = scrub(obj.messageBn), en = scrub(obj.message);
    return state.lang === "bn" ? (bn || en) : (en || bn);
  }
 // Bilingual backend errors ("Bangla / English"): show one side only.
  function pickError(text) {
    const raw = scrub(text);
    const parts = raw.split(" / ");
    if (parts.length !== 2) return raw;
    const hasBn = (x) => /[\u0980-\u09FF]/.test(x);
    let bnPart = parts[0], enPart = parts[1];
    if (hasBn(enPart) && !hasBn(bnPart)) { bnPart = parts[1]; enPart = parts[0]; }
    return state.lang === "bn" ? bnPart : enPart;
  }
  function scrub(text) {
    return String(text == null ? "" : text)
      .replace(/[a-z][a-z0-9+.-]*:\/\/\S+/gi, "")
      .replace(/\b[0-9a-f]{32,}\b/gi, "")
      .replace(/\s{2,}/g, " ")
      .trim();
  }

 // contract: backend returns flattened fields AND nested objects.
 // Unwrap defensively so needs_download etc. can never be missed again.
  function unwrapConnect(data) {
    if (!data || typeof data !== "object") return {};
    return data.connect && typeof data.connect === "object" ? data.connect : data;
  }
  function unwrapVoice(data) {
    if (!data || typeof data !== "object") return {};
    return data.voice && typeof data.voice === "object" ? data.voice : data;
  }

  function showToast(text, small) {
    const el = $("toast");
    el.textContent = text;
    el.classList.toggle("small", !!small); // cute mini toast
    if (toastTimer) clearTimeout(toastTimer);
    if (toastExitTimer) { clearTimeout(toastExitTimer); toastExitTimer = null; }
    el.classList.remove("hidden", "toast-out");
 // Restart the enter animation cleanly on re-trigger.
    el.style.animation = "none"; void el.offsetWidth; el.style.animation = "";
    toastTimer = setTimeout(() => {
      toastTimer = null;
      if (reducedMotion()) { el.classList.add("hidden"); return; }
      el.classList.add("toast-out");
      toastExitTimer = setTimeout(() => {
        toastExitTimer = null;
        el.classList.add("hidden");
        el.classList.remove("toast-out");
      }, 140);
    }, small ? 1600 : 3400);
  }
 // Popover/palette exit (~70% of enter), then really hide.
 // Pointer events off during exit so input is never held.
  function cancelPopExit(el) {
    if (el && el._popExitTimer) {
      clearTimeout(el._popExitTimer); el._popExitTimer = null;
    }
    if (el) el.classList.remove("pop-out");
  }
  function popExit(el, done) {
    if (!el || el.classList.contains("hidden") || reducedMotion()) {
      if (el) { cancelPopExit(el); el.classList.add("hidden"); }
      if (done) done();
      return;
    }
    cancelPopExit(el);
    el.classList.add("pop-out");
    el._popExitTimer = setTimeout(() => {
      el._popExitTimer = null;
      el.classList.remove("pop-out");
      el.classList.add("hidden");
      if (done) done();
    }, 126);
  }

 // Plain-language error + one-tap retry. Never raw error text.
  function showError(key, retry) {
    retryFn = typeof retry === "function" ? retry : null;
    $("errorText").textContent = t(key);
    $("btnRetry").classList.toggle("hidden", !retryFn);
    $("errorBox").classList.remove("hidden");
 forceExpand(); // never clipped; approval/error break out of voice pill
  }
  function hideError() {
    retryFn = null;
    $("errorBox").classList.add("hidden");
  }

  function timeoutSignal(ms) {
    if (typeof AbortController === "undefined") return undefined;
    const c = new AbortController();
    setTimeout(() => { try { c.abort(); } catch (e) {} }, ms);
    return c.signal;
  }
  async function api(path, method, body, signal) {
    const opts = { method: method || "GET", credentials: "same-origin", headers: {} };
    if (signal) opts.signal = signal;
    if (opts.method === "POST") {
      opts.headers["Content-Type"] = "application/json";
      opts.headers["X-Orbital-CSRF"] = state.csrf;
      opts.body = JSON.stringify(body || {});
    }
    const res = await fetch(path, opts);
    let data = {};
    const ctype = res.headers.get("Content-Type") || "";
    if (ctype.indexOf("application/json") !== -1) {
      data = await res.json().catch(() => ({}));
    }
    if (!res.ok) { const e = new Error("request failed"); e.data = data; throw e; }
    return data;
  }

 // Backend UI contract (window sizing / drag / on-screen highlight).
 // Fail silently if the endpoint is absent.
  function uiPost(path, body) {
    if (!state.csrf) return;
    fetch(path, {
      method: "POST",
      credentials: "same-origin",
      headers: {
        "Content-Type": "application/json",
        "X-Orbital-CSRF": state.csrf
      },
      body: JSON.stringify(body || {})
    }).catch(() => {});
  }
  function overlay(kind, data) {
    const body = { kind: kind };
    if (data) {
      ["x", "y", "w", "h"].forEach((k) => {
        if (typeof data[k] === "number" && isFinite(data[k])) body[k] = data[k];
      });
      if (data.text) body.text = scrub(data.text);
    }
    uiPost("/api/ui/overlay", body);
  }
 // Returns true when a circle was drawn. The overlay holds ONE
 // command (last wins), so callers must not follow a circle with
 // a note or the note replaces/clobbers the guide circle.
  function overlayTarget(data, text) {
    if (data && typeof data.x === "number" && typeof data.y === "number") {
      overlay("circle", {
        x: data.x, y: data.y, w: data.w, h: data.h,
        text: text || data.description || data.reply || ""
      });
      return true;
    }
    return false;
  }

  function openDialog(dlg) {
    if (typeof dlg.showModal === "function") { if (!dlg.open) dlg.showModal(); }
    else dlg.setAttribute("open", "");
  }
  function closeDialog(dlg) {
    if (typeof dlg.close === "function" && dlg.open) dlg.close();
    else dlg.removeAttribute("open");
  }

 // ---------- mode / status ----------

  function setMode(mode, fromServer) {
    if (mode !== "orb" && mode !== "pill" && mode !== "ask" &&
        mode !== "expanded" && mode !== "big") return;
 // Windows-only big window (user correction): Mac keeps
 // pill/expanded exactly as before, never enters big.
    if (mode === "big" && state.platform && state.platform !== "windows") {
      mode = "expanded";
    }
    if (!fromServer) lastLocalModeAt = Date.now();
    const changed = state.mode !== mode;
    const prevMode = state.mode;
    state.mode = mode;
    if (changed && document.body.classList) {
      document.body.setAttribute("data-from-mode", prevMode || "");
      document.body.classList.remove("morphing");
 void document.body.offsetWidth; // restart water-drop morph
      document.body.classList.add("morphing");
      clearTimeout(setMode._morphTimer);
      setMode._morphTimer = setTimeout(() =>
        document.body.classList.remove("morphing"), 420);
    }
    if (mode === "pill" || mode === "big") prevSurfacedMode = mode;
    document.body.setAttribute("data-mode", mode);
 // ask = pill + Ask Orbital box ONLY; expanded = full panel.
 // big = sidebar + chat + composer, same DOM.
    $("expanded").classList.toggle("hidden", mode !== "expanded" && mode !== "big");
    const askOpen = mode === "ask" || mode === "expanded" || mode === "big";
    $("chatForm").classList.toggle("hidden", !askOpen);
    $("btnTextToggle").setAttribute("aria-expanded", askOpen ? "true" : "false");
    $("btnExpand").setAttribute("aria-expanded", mode === "big" ? "true" : "false");
    $("btnExpand").setAttribute("aria-label",
      t(mode === "big" ? "collapse_aria" : "expand_aria"));
    layoutBigComposer(mode === "big");
    renderNav();
    requestAnimationFrame(() => { if (orb) orb.resize(); });
    if (changed && !fromServer) uiPost("/api/ui/state", { mode: mode });
    if (mode === "orb") { uiPost("/api/ui/typing", { typing: false }); $("notifyCard").classList.add("hidden"); if (paletteOpen()) closePalette(); } // clear typing guard
 scheduleIdleShrink(); // idle pill -> tiny orb (never big)
 refreshLiveStream(); // MJPEG only while expanded/big + visible (battery)
  }

 // big-window helpers. prevSurfacedMode: orb click restores
 // pill or big, whichever was last. voicePrevMode: voice shrinks
 // big -> listening pill and restores on end/stop. workingRestoreBig:
 // computer action shrinks big -> pill, restores after.
  let prevSurfacedMode = "pill";
  let voicePrevMode = null;
  let workingRestoreBig = false;
 const queueClearedIds = {}; // cleared-history ids: queue line never resurrects
 let bigComposerHome = null; // placeholders for brain select + mic

 // Composer order in big: [attach][input][brain select][mic][Enter].
 // Same nodes reparented in/out; placeholders restore exact spots.
  function layoutBigComposer(on) {
    if (typeof document === "undefined" ||
        typeof document.createComment !== "function") return;
    const form = $("chatForm"), send = $("btnSend");
    const brain = $("brainSelect"), mic = $("btnMic");
    if (!form || !send || !brain || !mic) return;
    if (on && !bigComposerHome) {
      bigComposerHome = {
        brain: document.createComment("brain-home"),
        mic: document.createComment("mic-home")
      };
      if (brain.parentNode) brain.parentNode.insertBefore(bigComposerHome.brain, brain);
      if (mic.parentNode) mic.parentNode.insertBefore(bigComposerHome.mic, mic);
      form.insertBefore(brain, send);
      form.insertBefore(mic, send);
    } else if (!on && bigComposerHome) {
      const home = bigComposerHome;
      bigComposerHome = null;
      if (home.brain.parentNode) home.brain.parentNode.insertBefore(brain, home.brain);
      if (home.mic.parentNode) home.mic.parentNode.insertBefore(mic, home.mic);
      if (home.brain.parentNode) home.brain.parentNode.removeChild(home.brain);
      if (home.mic.parentNode) home.mic.parentNode.removeChild(home.mic);
    }
  }

 // Approval/error/consent must never hide in the voice pill.
 // C hybrid: pill is fully usable alone — Allow surfaces in the
 // expanded panel; big only when voice/work started from big.
  function forceExpand() {
    if (state.mode === "expanded" || state.mode === "big") return;
    setMode(voicePrevMode === "big" ? "big" : "expanded");
  }
 // Ask HUD has no brain row / connect strip: anything that needs
 // the connect strip surfaces the expanded panel (or big).
  function focusComposer() {
    if (state.mode !== "big" && state.mode !== "expanded" && state.mode !== "ask") return;
    const input = $("chatInput");
    if (input && !state.recording && !state.liveVoice) {
      try { input.focus({ preventScroll: true }); } catch (e) { input.focus(); }
    }
  }
  function surfaceConnectStrip() {
    if (state.mode === "orb" || state.mode === "pill" ||
        state.mode === "ask") forceExpand();
  }

  function enterVoicePill() {
    if (state.mode === "big" || state.mode === "expanded") {
      voicePrevMode = state.mode;
      setMode("pill"); // compact listening pill, controls visible
    }
  }
  function exitVoicePill() {
    const prev = voicePrevMode;
    voicePrevMode = null;
    if (prev && state.mode === "pill" && !approvalShowingId) setMode(prev);
  }

 // Sidebar active state (big only; harmless elsewhere). The
 // entry that opened the panel stays active (Brain Update and
 // Learned included); a panel opened by its own summary falls
 // back to that panel's main entry.
  function syncNavThumb(el) {
    const side = $("bigSidebar"); if (!side) return;
    let thumb = side.querySelector(".nav-thumb");
    if (!thumb) {
      thumb = document.createElement("span");
      thumb.className = "nav-thumb no-anim";
      thumb.setAttribute("aria-hidden", "true");
      side.insertBefore(thumb, side.firstChild);
      side.classList.add("has-nav-thumb");
      side.addEventListener("pointerover", (ev) => {
        const b = ev.target.closest &&
          ev.target.closest(".nav-btn,.nav-recent,.nav-profile");
        if (b) syncNavThumb(b);
      });
      side.addEventListener("pointerleave", () => renderNav());
    }
    if (!el || !el.offsetWidth ||
        el.classList.contains("nav-recent")) { thumb.style.opacity = "0"; return; }
    const key = el.id + ":" + el.offsetTop + ":" + el.offsetWidth;
    if (thumb.dataset.key === key && thumb.style.opacity === "1") return;
    thumb.dataset.key = key;
    const sr = side.getBoundingClientRect(), r = el.getBoundingClientRect();
    const scale = side.offsetWidth ? sr.width / side.offsetWidth : 1;
    thumb.style.width = (r.width / scale) + "px";
    thumb.style.height = (r.height / scale) + "px";
    thumb.style.transform = "translate(" + ((r.left - sr.left) / scale) + "px," +
      ((r.top - sr.top) / scale + side.scrollTop) + "px)";
    thumb.style.opacity = "1";
    requestAnimationFrame(() => thumb.classList.remove("no-anim"));
  }
  function renderNav() {
    const side = $("bigSidebar");
    if (!side || !side.querySelectorAll) return;
    const settingsOpen = !!($("settingsBox") && $("settingsBox").open);
    const brainOpen = !!($("brainPanelBox") && $("brainPanelBox").open);
    const updatesOpen = !!($("updatesPanelBox") && $("updatesPanelBox").open);
    const panelEntry = { navBrain: brainOpen, navLearned: brainOpen,
      navSettings: settingsOpen, btnUpdateIcon: updatesOpen };
    const active = (state.navPanel && panelEntry[state.navPanel])
      ? state.navPanel
      : updatesOpen ? "btnUpdateIcon"
      : brainOpen ? "navBrain"
      : settingsOpen ? "navSettings"
      : state.liveVoice ? "navLiveVoice"
      : state.recording ? "navVoice"
      : "navChat";
    const ns = $("navSettings"); if (ns) ns.setAttribute("aria-expanded", settingsOpen ? "true" : "false");
    const nu = $("btnUpdateIcon"); if (nu) nu.setAttribute("aria-expanded", updatesOpen ? "true" : "false");
    const nb = $("navBrain"); if (nb) nb.setAttribute("aria-expanded", brainOpen ? "true" : "false");
    side.querySelectorAll(".nav-btn, .nav-profile, .nav-icon-btn").forEach((b) => {
      const on = b.id === active;
      b.classList.toggle("active", on);
      if (on) b.setAttribute("aria-current", "page");
      else b.removeAttribute("aria-current");
    });
    syncNavThumb($(active));
    const nv = $("navVoice"), nlv = $("navLiveVoice");
    if (nv) nv.setAttribute("aria-pressed",
      state.recording && !state.liveVoice ? "true" : "false");
    if (nlv) nlv.setAttribute("aria-pressed", state.liveVoice ? "true" : "false");
  }

 // Recents: latest own messages, click scrolls to them. Truthful
 // (built from the real chat stream, never invented history).
  function renderRecents() {
    const list = $("navRecentList");
    if (!list) return;
    list.replaceChildren();
    const msgs = $("chatStream").querySelectorAll(".msg.user");
    if (msgs.length === 0 && storedRecents.length) {
      const seen0 = [];
      for (let i = storedRecents.length - 1; i >= 0 && seen0.length < 6; i--) {
        const text = String(storedRecents[i] || "").trim();
        if (!text || seen0.indexOf(text) !== -1) continue;
        seen0.push(text);
        const b = document.createElement("button");
        b.type = "button"; b.className = "nav-recent"; b.textContent = text; b.title = text;
        b.addEventListener("click", () => { closePanels(); restoreChatHistory(); });
        list.appendChild(b);
      }
      return;
    }
    const seen = [];
    for (let i = msgs.length - 1; i >= 0 && seen.length < 6; i--) {
      const text = (msgs[i].firstChild && msgs[i].firstChild.textContent || msgs[i].textContent || "").trim();
      if (!text || seen.indexOf(text) !== -1) continue;
      seen.push(text);
      const b = document.createElement("button");
      b.type = "button"; b.className = "nav-recent"; b.textContent = text;
      b.title = text;
      const target = msgs[i];
      b.addEventListener("click", () => {
        closePanels();
        target.scrollIntoView({ block: "center" });
      });
      list.appendChild(b);
    }
  }
 // Close confirm (Windows X / Alt+F4 / Quit): Allow = full quit
 // teardown via /api/quit, Cancel = stay. Never silent.
  function showCloseConfirm() {
    if (state.mode === "orb" || state.mode === "pill") {
      setMode(state.platform === "windows" ? "big" : "expanded");
    }
    openDialog($("closeConfirmDialog"));
  }
  function renderMaximizeBtn() {
    const b = $("btnBigMaximize");
    if (!b) return;
    const label = t(state.maximized ? "restore_aria" : "maximize_aria");
    b.setAttribute("aria-label", label);
    b.setAttribute("aria-pressed", state.maximized ? "true" : "false");
    b.title = label;
  }
  function closePanels() {
    const b = $("brainPanelBox"), st = $("settingsBox"), up = $("updatesPanelBox");
    if (b) b.open = false;
    if (st) st.open = false;
    if (up) up.open = false;
    state.navPanel = null;
    renderNav();
  }

 // ONE queue line: count + state + oldest age, auto-clear empty.
  function queueAgeText(sec) {
    sec = Math.max(0, Math.floor(sec || 0));
    if (sec < 60) return t("queue_age_s", { n: sec });
    if (sec < 3600) return t("queue_age_m", { n: Math.floor(sec / 60) });
    return t("queue_age_h", { n: Math.floor(sec / 3600) });
  }
  setInterval(() => {
    if (Object.keys(museWaiting).length) renderQueueStatus();
  }, 600);
  function renderQueueStatus() {
    const el = $("queueStatus");
    if (!el) return;
    const now = Date.now();
    let n = 0, oldest = 0, picked = false;
    Object.keys(museWaiting).forEach((id) => {
      if (queueClearedIds[id]) return;
      const e = museWaiting[id] || {};
      n++;
      if (e.state === "picked") picked = true;
      const age = (e.ageSec || 0) + (e.seenAt ? (now - e.seenAt) / 1000 : 0);
      if (age > oldest) oldest = age;
    });
    if (!n) {
      el.classList.add("hidden");
      return;
    }
 // Percentage only (no timer): honest estimate — waiting rises
 // toward 40%, picked/working toward 95%, 100% only on reply.
    const cap = picked ? 95 : 40;
    const pct = Math.min(cap, Math.max(2,
      Math.round(cap * (1 - Math.exp(-oldest / 45)))));
    const txt = $("queueStatusText"), fill = $("jobBarFill"), pc = $("jobPct");
    if (txt) txt.textContent = t(picked ? "queue_working" : "queue_waiting", { n: n });
    if (fill) fill.style.width = pct + "%";
    if (pc) pc.textContent = pct + "%";
    el.setAttribute("aria-valuenow", String(pct));
    el.classList.remove("hidden");
  }

 // SkyDive-like idle shrink: pill -> tiny transparent orb in
 // the corner after 10s idle; hover/click/wake smoothly expands
 // back. Never shrinks while recording/working/approval/typing/
 // connecting/hovering/focused, so mic + recording controls stay
 // reachable and are never hidden mid-task.
 // ---------- Task state for the status line,
 // Privacy Lens, animation throttle (reduced motion) ----------
 // Truthful only: every line derives from real step/approval/
 // pending/share state the backend already sent. No invented
 // confidence percentages.
 let taskState = null; // {phase, steps, uncertainKey, proofParts, at}
  function taskStepLabel(st) {
    const raw = state.lang === "bn"
      ? (st.labelBn || st.label) : (st.label || st.labelBn);
    return scrub(raw || st.action || "");
  }
  function renderTaskState() { /* clean UI: simple status + % only */ }
  function clearTaskState() { taskState = null; renderTaskState(); }
 // Derive task state from a chat/control response.
  function updateTaskState(data) {
    if (!data || typeof data !== "object") return;
    const steps = Array.isArray(data.steps) ? data.steps : [];
    const at = new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    if (!steps.length && !data.needsApproval && !data.pendingMuseId) {
      if (taskState && taskState.phase === "shadow") return; // keep preview
 taskState = null; renderTaskState(); return; // plain chat: no card
    }
    const done = steps.filter((st) => st.status === "done").length;
    const failed = steps.some((st) =>
      st.status === "failed" || st.status === "cancelled");
    const guide = steps.some((st) => st.status === "guide");
    const pending = steps.some((st) =>
      ["pending", "running", "needs_confirm"].indexOf(st.status) !== -1);
    const phase = guide || data.needsApproval ? "shadow"
      : steps.length && done === steps.length ? "done" : "live";
    const uncertainKey = data.needsApproval ? "status_uncertain_approval"
      : data.pendingMuseId ? "status_uncertain_waiting"
      : failed ? "status_uncertain_failed"
      : guide ? "status_uncertain_guide"
      : pending ? "status_uncertain_partial"
      : steps.length && done === steps.length ? "status_certain_done" : "";
    const proofParts = [];
    if (steps.length) {
      proofParts.push(() => t("status_proof_steps",
        { done: done, total: steps.length }));
    }
    if (steps.some((st) => st.action === "screenshot" && st.status === "done")) {
      proofParts.push(() => t("status_proof_screen"));
    }
    if (guide || data.needsApproval) {
      proofParts.push(() => t("status_proof_no_action"));
    }
    const engine = scrub(data.provider || data.engine || "");
    if (engine) proofParts.push(engine);
    proofParts.push(at);
    taskState = { phase: phase, steps: steps, uncertainKey: uncertainKey,
      proofParts: proofParts };
    renderTaskState();
  }
  function setTaskUncertainty(key, phase) {
    if (!taskState) {
      taskState = { phase: phase || "shadow", steps: [], uncertainKey: key,
        proofParts: [() => t("status_proof_no_action")] };
    } else {
      taskState.uncertainKey = key;
      if (phase) taskState.phase = phase;
    }
    renderTaskState();
  }
 // Privacy Lens: what screen scope is shared + whether Live is on.
  function renderPrivacyLens() {
    const scope = state.config.shareScope || "full";
    const label = t("privacy_lens") + ": " + t("share_" + scope) +
      "";
    const chip = $("privacyLens");
    if (chip) {
      chip.textContent = "\u25ce " + label;
      chip.classList.toggle("on", !!state.live);
      chip.setAttribute("aria-label", label);
      chip.title = label;
    }
    const badge = $("privacyLensLive");
    if (badge) badge.textContent = state.live ? label : "";
  }

 // Animation throttle + reduced motion: one matchMedia source of
 // truth; CSS kills animation/transition, JS throttles waveform
 // (~12fps), cursor light, and freezes the orb to a static frame.
  const reducedMotionQuery = typeof window !== "undefined" &&
    window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : null;
  function reducedMotion() {
    return !!(reducedMotionQuery && reducedMotionQuery.matches);
  }
  function applyReducedMotion() {
    const reduced = reducedMotion();
    document.body.setAttribute("data-reduced-motion", reduced ? "true" : "false");
    if (orb) {
      orb.reduced = reduced;
      if (reduced && orb.timer) { clearInterval(orb.timer); orb.timer = null; }
      if (!reduced && !orb.timer && orb.tick) {
        orb.timer = setInterval(() => {
          const n = performance.now();
          if (n - orb.lastFrame > 250) { orb.raf = null; orb.tick(n); }
        }, 83);
      }
 if (orb.wake) orb.wake(); // one static frame when reduced
    }
  }
  function initReducedMotion() {
    applyReducedMotion();
    if (reducedMotionQuery && reducedMotionQuery.addEventListener) {
      reducedMotionQuery.addEventListener("change", applyReducedMotion);
    }
  }

  const IDLE_SHRINK_MS = 10000;
  let idleShrinkTimer = null;
  let pillHover = false;
  function idleShrinkBlocked() {
    const ae = document.activeElement;
    const typing = !!(ae && (ae.tagName === "INPUT" || ae.tagName === "TEXTAREA" ||
      ae.tagName === "SELECT" || ae.isContentEditable));
    return state.mode !== "pill" || state.recording || state.busy ||
      state.voiceSession || state.liveVoice || typing || pillHover ||
      approvalQueue.length > 0 || !!approvalShowingId ||
      state.connectState === "connecting" ||
      (state.connectState === "ready" && !state.connectCopied && !state.museConnected);
  }
  function scheduleIdleShrink() {
    if (idleShrinkTimer) { clearTimeout(idleShrinkTimer); idleShrinkTimer = null; }
    if (state.mode !== "pill") return;
    idleShrinkTimer = setTimeout(() => {
      idleShrinkTimer = null;
      if (idleShrinkBlocked()) { scheduleIdleShrink(); return; }
      setMode("orb"); // tiny corner orb; wake/hover/click expands
    }, IDLE_SHRINK_MS);
  }
  function initIdleShrink() {
    const pill = $("pill");
    if (!pill) return;
    pill.addEventListener("mouseenter", () => {
      pillHover = true;
      if (state.mode === "orb") setMode("pill"); // hover expands
      scheduleIdleShrink();
    });
    pill.addEventListener("mouseleave", () => {
      pillHover = false;
      scheduleIdleShrink();
    });
    ["pointerdown", "keydown", "focusin"].forEach((ev) =>
      pill.addEventListener(ev, scheduleIdleShrink));
  }

  function phase() {
    if (state.liveVoice) {
      if (state.muted) return "muted";
      if (state.livePhase === "speaking") return "speaking";
      if (state.livePhase === "waiting") return "waiting";
      if (state.livePhase === "thinking") return "working";
      return "listening";
    }
    if (state.recording) return state.muted ? "muted" : "listening";
    if (state.voicePaused && !state.busy) return "paused";
    if (state.busy || WORKING_KEYS.indexOf(state.statusKey) !== -1) return "working";
    if (state.statusKey === "status_stopped") return "stopped";
 if (state.flashPhase) return state.flashPhase; // verifying/done
    return "ready";
  }

 // Skydive narration: after real steps finish, Verifying -> Done
 // -> Ready (never shown for chat-only or failed/pending plans).
  let flashTimer = null;
  function flashVerifyingDone() {
    if (taskState) setTaskUncertainty("status_uncertain_checking", "live");
    state.flashPhase = "verifying"; renderStatus();
    clearTimeout(flashTimer);
    flashTimer = setTimeout(() => {
      state.flashPhase = "done"; renderStatus();
      flashTimer = setTimeout(() => {
        state.flashPhase = null; renderStatus();
        if (taskState && taskState.uncertainKey === "status_uncertain_checking") {
          taskState.phase = "done";
          setTaskUncertainty("status_certain_done", "done");
        }
      }, 1100);
    }, 650);
  }
  function renderStatus() {
    const p = phase();
    document.body.setAttribute("data-phase", p);
 // Status strip: Ready / Listening / Thinking / Acting / Waiting.
    const labelKey = p === "working"
      ? (state.statusKey === "status_acting" ? "status_short_acting"
         : "status_short_thinking")
      : "status_short_" + p;
    $("statusLine").textContent = t(labelKey);
    const detailKeys = [
      "status_live_on", "status_live_off", "status_connected", "status_not_connected",
      "status_stopped", "status_error", "status_voice_downloading",
      "status_speaking", "status_transcribing", "status_paused",
      "status_heard", "status_live_listening", "status_live_speaking",
      "status_live_waiting"
    ];
    $("statusDetail").textContent =
      ((!state.recording || state.liveVoice) && detailKeys.indexOf(state.statusKey) !== -1)
        ? t(state.statusKey) : "";
 // Stop is visible in the pill only while working/listening.
    $("btnStopPill").classList.remove("hidden"); $("btnStopPill").classList.toggle("slot-hidden", !(state.recording || state.busy || state.stopped || state.liveVoice));
    renderStopToggle();
    $("btnMicMute").classList.toggle("hidden", !(state.recording || state.liveVoice));
    $("btnMic").classList.toggle("hidden", !!(state.recording || state.liveVoice));
    $("btnMic").classList.toggle("active", !!state.voiceSession);
    $("btnMic").setAttribute("aria-pressed", state.recording ? "true" : "false");
    $("waveform").classList.toggle("hidden", !(state.recording || state.liveVoice));
    $("micMeter").classList.toggle("hidden", !(state.recording || state.liveVoice));
    renderLiveVoice();
    $("waveform").classList.toggle("muted", state.muted);
    renderNav();
    if (orb) orb.setState(state.orbState);
  }

  function setStatus(key, orbState) {
    var prev = state.orbState;
    state.statusKey = key;
    if (orbState) state.orbState = orbState;
    renderStatus();
    if (orb && orb.pulse) {
      if (key === "status_error") orb.pulse("error");
      else if (key === "status_ready" &&
        (prev === "thinking" || prev === "acting" || prev === "speaking"))
        orb.pulse("success");
    }
  }

  function setInterim(text) {
    const el = $("interimText");
    el.textContent = text || "";
    el.classList.toggle("hidden", !text);
  }

 // ---------- language / theme / config ----------

 // Segmented/toggle buttons: .active and aria-pressed always agree.
  function setPressed(el, on) {
    if (!el) return;
    el.classList.toggle("active", !!on);
    el.setAttribute("aria-pressed", on ? "true" : "false");
    const seg = el.closest ? el.closest(".segmented") : null;
    if (seg) syncSegThumb(seg);
  }
 // Sliding highlight thumb for every segmented control. Created
 // once, moved with transform; ResizeObserver keeps it correct
 // across resize/reflow/language change (event-driven, no loop).
  function syncSegThumb(seg) {
    const thumb = seg.querySelector(".seg-thumb");
    if (!thumb) return;
    const active = seg.querySelector(".seg-btn.active");
    if (!active || !active.offsetWidth) { thumb.style.opacity = "0"; return; }
    const first = !seg.dataset.thumbPlaced;
    if (first) thumb.classList.add("no-anim");
    thumb.style.width = active.offsetWidth + "px";
    thumb.style.height = active.offsetHeight + "px";
    thumb.style.transform = "translate(" + active.offsetLeft + "px," +
      active.offsetTop + "px)";
    thumb.style.opacity = "1";
    seg.dataset.thumbPlaced = "1";
    if (first) requestAnimationFrame(() => thumb.classList.remove("no-anim"));
  }
  function syncAllSegThumbs() {
    document.querySelectorAll(".segmented").forEach(syncSegThumb);
  }
  function initSegThumbs() {
    document.querySelectorAll(".segmented").forEach((seg) => {
      if (seg.querySelector(".seg-thumb")) return;
      const thumb = document.createElement("span");
      thumb.className = "seg-thumb";
      thumb.setAttribute("aria-hidden", "true");
      seg.insertBefore(thumb, seg.firstChild);
      seg.classList.add("has-thumb");
      if (typeof ResizeObserver !== "undefined") {
        new ResizeObserver(() => syncSegThumb(seg)).observe(seg);
      }
    });
    syncAllSegThumbs();
    window.addEventListener("resize", syncAllSegThumbs);
  }

  function applyI18n() {
    document.documentElement.lang = state.lang === "bn" ? "bn" : "en";
    document.querySelectorAll("[data-i18n]").forEach((el) => {
      el.textContent = t(el.getAttribute("data-i18n"));
    });
    document.querySelectorAll("[data-i18n-ph]").forEach((el) => {
      el.setAttribute("placeholder", t(el.getAttribute("data-i18n-ph")));
    });
    document.querySelectorAll("[data-i18n-aria]").forEach((el) => {
      el.setAttribute("aria-label", t(el.getAttribute("data-i18n-aria")));
    });
 // X fully quits on every platform (user rule); minimize hides.
    $("btnMinimize").setAttribute("aria-label", t("close_quit_aria"));
    $("btnMinimize").title = t("close_quit_aria");
    document.querySelectorAll("[data-i18n-title]").forEach((el) => {
      el.setAttribute("title", t(el.getAttribute("data-i18n-title")));
    });
    setPressed($("setLangEn"), state.lang === "en");
    setPressed($("setLangBn"), state.lang === "bn");
    if (state.recording && !recorder.partialText) setInterim(t("listening_live"));
    renderStatus();
    renderMute();
    renderLiveState();
    renderLiveVoice();
    renderVoiceState();
    renderChatHistory();
    renderConnectState();
    renderAIProviders();
    renderBrainSelector();
    renderQueueStatus();
    document.documentElement.style.setProperty("--greeting", JSON.stringify(t("greeting")));
    if (state.notifyRender) state.notifyRender();
    renderMaximizeBtn();
 applyConfigToControls(); // segmented/share labels in new language
 renderAttachments(); // chip remove title/aria in new language
 renderDoctor(); // doctor names/details in new language
    if (typeof renderUpdateMessage === "function") renderUpdateMessage();
    if (paletteOpen()) renderPalette();
    renderTaskState();
    renderPrivacyLens();
    renderLLM();
    showBrainUpdate(state.brainUpdate);
 setMode(state.mode); // refresh expand/collapse label
  }

  function themeMode() {
    try { return localStorage.getItem("orbital.themeMode") || "dark"; } catch (e) { return "dark"; }
  }
  let themeAnimTimer = null;
  function applyTheme() {
    const root = document.documentElement;
    const mode = themeMode();
    const prevTheme = root.getAttribute("data-theme");
    const prevColor = root.getAttribute("data-color");
    const changed = (prevTheme && prevTheme !== state.theme) ||
      (prevColor && prevColor !== mode);
    const reducedTransparency = window.matchMedia &&
      window.matchMedia("(prefers-reduced-transparency: reduce)").matches;
    if (changed && !reducedMotion() && !reducedTransparency) {
      root.setAttribute("data-theme-anim", "");
      if (themeAnimTimer) clearTimeout(themeAnimTimer);
      themeAnimTimer = setTimeout(() => {
        themeAnimTimer = null;
        root.removeAttribute("data-theme-anim");
      }, 300);
    }
    root.setAttribute("data-theme", state.theme);
    root.setAttribute("data-color", mode);
    const tb = $("btnThemeMode");
    if (tb) { const label = t("theme_" + mode); tb.title = label; tb.setAttribute("aria-label", label); }
    setPressed($("setThemeNormal"), state.theme === "normal");
    setPressed($("setThemeGlass"), state.theme === "glass");
  }

  function applyConfigToControls() {
    $("chkSafeMode").checked = !!state.config.safeMode;
    const safeState = $("safeModeState");
    if (safeState) safeState.textContent = state.config.safeMode ? t("safe_on") : t("safe_off");
    $("chkVoiceEnabled").checked = !!state.config.voiceEnabled;
    $("chkLearning").checked = state.config.learningEnabled !== false;
    $("chkLearningShare").checked = state.config.learningShareConsent === true;
    $("chkLocalLlm").checked = !!state.config.useLocalLlm;
    setPressed($("voiceLangAuto"), state.voiceLang === "auto");
    setPressed($("voiceLangEn"), state.voiceLang === "en");
    setPressed($("voiceLangBn"), state.voiceLang === "bn");
 // Duplicate mode controls must agree: the Guide/Do segmented
 // reflects the real control mode — in Read-only/Background
 // NEITHER is active (Do used to light up falsely there).
    const controlMode = state.config.controlMode ||
      (state.config.guideMode ? "guide" : "do");
    setPressed($("btnGuide"), controlMode === "guide");
    setPressed($("btnDo"), controlMode === "do");
    if ($("selControlMode")) $("selControlMode").value = controlMode;
    if ($("selSafetyLevel")) $("selSafetyLevel").value = state.config.safetyLevel || "smart";
    const shareScope = state.config.shareScope || "full";
    if ($("selShareScope")) $("selShareScope").value = shareScope;
    if ($("chkDualCheck")) $("chkDualCheck").checked = state.config.dualCheck !== false;
    if ($("shareWindowName") && document.activeElement !== $("shareWindowName")) $("shareWindowName").value = state.config.shareWindow || "";
 // Window-title field only for window scope; area hint only
 // for area scope, so the label always matches what is shared.
    if ($("shareWindowRow")) $("shareWindowRow").classList.toggle("hidden", shareScope !== "window");
    if ($("shareAreaHint")) $("shareAreaHint").classList.toggle("hidden", shareScope !== "area");
    renderPrivacyLens();
    setPressed($("speedDeliberate"), state.config.actionSpeed === "deliberate");
    setPressed($("speedBalanced"), state.config.actionSpeed === "balanced");
    setPressed($("speedFast"), state.config.actionSpeed === "fast");
    renderWake();
    if (document.activeElement !== $("customInstructions")) {
      $("customInstructions").value = state.config.customInstructions || "";
    }
  }

 // Dedicated patches ONLY: a full-config save races Safe/Guide toggles
 // and can revert them. Callers pass exactly the field they changed.
  async function saveConfig(patch) {
    if (!patch || !Object.keys(patch).length) return false;
    try {
      const data = await api("/api/config", "POST", patch);
      if (data && data.config) mergeConfig(data.config);
      if (data && data.needsApproval && data.approvalId) {
 // approval card decides (Tier-3 actions only).
        queueApproval(data);
      }
      applyConfigToControls();
      return true;
    } catch (e) {
      showToast(t("error_generic"));
      return false;
    }
  }

  function mergeConfig(cfg) {
    if (!cfg || typeof cfg !== "object") return;
    if (cfg.language === "en" || cfg.language === "bn") {
      state.config.language = cfg.language;
      state.lang = cfg.language;
    }
    if (cfg.theme === "normal" || cfg.theme === "glass") {
      state.config.theme = cfg.theme;
      state.theme = cfg.theme;
    }
    if (typeof cfg.safeMode === "boolean") state.config.safeMode = cfg.safeMode;
    if (typeof cfg.voiceEnabled === "boolean") state.config.voiceEnabled = cfg.voiceEnabled;
    if (typeof cfg.useLocalLlm === "boolean") state.config.useLocalLlm = cfg.useLocalLlm;
    if (typeof cfg.guideMode === "boolean") state.config.guideMode = cfg.guideMode;
    if (["do", "guide", "readonly", "background"].indexOf(cfg.controlMode) !== -1) {
      state.config.controlMode = cfg.controlMode;
      state.config.guideMode = cfg.controlMode === "guide"; // mirror
    } else if (typeof cfg.guideMode === "boolean" &&
        ["readonly", "background"].indexOf(state.config.controlMode) === -1) {
      state.config.controlMode = cfg.guideMode ? "guide" : "do";
    }
    if (cfg.safetyLevel) state.config.safetyLevel = cfg.safetyLevel;
    if (typeof cfg.dualCheck === "boolean") state.config.dualCheck = cfg.dualCheck;
    if (cfg.shareScope) state.config.shareScope = cfg.shareScope;
    if (typeof cfg.shareWindow === "string") state.config.shareWindow = cfg.shareWindow;
    if (Array.isArray(cfg.shareArea) && cfg.shareArea.length === 4) {
 state.config.shareArea = cfg.shareArea.slice(); // custom area kept
    }
    if (["deliberate", "balanced", "fast"].indexOf(cfg.actionSpeed) !== -1) {
      state.config.actionSpeed = cfg.actionSpeed;
    }
    if (typeof cfg.customInstructions === "string") {
      state.config.customInstructions = cfg.customInstructions;
    }
    if (["auto", "en", "bn"].indexOf(cfg.voiceLang) !== -1) state.voiceLang = cfg.voiceLang;
    if (typeof cfg.wakeWord === "boolean") state.config.wakeWord = cfg.wakeWord;
    if (cfg.voiceMode === "wake" || cfg.voiceMode === "manual") state.config.voiceMode = cfg.voiceMode;
    if (typeof cfg.wakeConsent === "boolean") state.config.wakeConsent = cfg.wakeConsent;
    if (typeof cfg.wakeAsked === "boolean") state.config.wakeAsked = cfg.wakeAsked;
    if (typeof cfg.learningEnabled === "boolean") state.config.learningEnabled = cfg.learningEnabled;
    if (typeof cfg.learningShareConsent === "boolean") state.config.learningShareConsent = cfg.learningShareConsent;
    if (typeof cfg.learningAgreementDone === "boolean") state.config.learningAgreementDone = cfg.learningAgreementDone;
    if (state.config.voiceMode !== "wake" || !state.config.wakeWord) stopWake(); // manual: mic fully off
  }

  function setLanguage(lang) {
    if (lang !== "en" && lang !== "bn") return;
    state.lang = lang;
    applyI18n();
    applyTheme();
    saveConfig({ language: lang });
  }
  function setTheme(theme) {
    if (theme !== "normal" && theme !== "glass") return;
    state.theme = theme;
    applyTheme();
    saveConfig({ theme: theme });
  }
  function setGuideMode(on) {
 // Send BOTH fields: guideMode alone cannot leave Read-only/
 // Background (backend keeps controlMode), which made the Do
 // button look dead in those modes.
    const mode = on ? "guide" : "do";
    state.config.guideMode = !!on;
    state.config.controlMode = mode;
    applyConfigToControls();
    saveConfig({ guideMode: !!on, controlMode: mode });
  }
  function setActionSpeed(speed) {
    state.config.actionSpeed = speed;
    applyConfigToControls();
    saveConfig({ actionSpeed: speed });
  }

 // ---------- approval card (chat + live click + bootstrap) ----------

 // ONE confirmation component for backend approvals AND local
 // confirms (confirmDialog below): same card, same FIFO queue, so
 // a local confirm waits behind a showing approval and vice versa.
 // Item: {approvalId, description, descriptionBn, target, tier,
 // consequence, consequenceBn, reversible, expiresInSec,
 // _resolve (backend result) | _local + _confirmResolve (boolean)}.
 // Backend approvals are Tier-3 unless the backend says otherwise.
  function approvalTier(item) {
    const n = Number(item && item.tier);
    if (n === 1 || n === 2 || n === 3) return n;
    return item && item._local ? 2 : 3;
  }
  function renderApprovalQueueCount() {
    const q = $("approvalQueue");
    if (!q) return;
    q.textContent = approvalQueue.length > 1
      ? t("approval_queue", { n: approvalQueue.length }) : "";
    q.classList.toggle("hidden", approvalQueue.length <= 1);
  }
  function queueApproval(item) {
    setTaskUncertainty("status_uncertain_approval", "shadow");
    setStatus("status_short_waiting", "waiting");
    if (!item || !item.approvalId) return;
    if (approvalQueue.some((q) => q.approvalId === item.approvalId)) return;
    approvalQueue.push(item);
    renderApprovalQueueCount();
    showNextApproval();
  }
  let localConfirmSeq = 0;
 // confirmDialog({message, tier, consequence, reversible}) ->
 // Promise<boolean>. Queues into the approval card (never a
 // native window.confirm); no auto-cancel timer for local asks.
  function confirmDialog(opts) {
    const o = opts || {};
    return new Promise((resolve) => {
      queueApproval({
        approvalId: "local-confirm-" + (++localConfirmSeq),
        description: String(o.message || ""),
        tier: o.tier, consequence: o.consequence || "",
        consequenceBn: o.consequenceBn || "",
        reversible: o.reversible,
        _local: true, _confirmResolve: resolve
      });
    });
  }
 // Stop paths clear the queue: settle local confirms as Cancel
 // (and backend waiters as not-ok) so no caller hangs forever.
  function clearApprovalQueue() {
    const items = approvalQueue;
    approvalQueue = []; approvalShowingId = "";
    clearApprovalTimer();
    const card = $("approvalCard");
    if (card) card.classList.add("hidden");
    items.forEach((item) => {
      if (item._confirmResolve) item._confirmResolve(false);
      else if (item._resolve) item._resolve({ ok: false });
    });
  }
  let approvalTimer = null;
  function clearApprovalTimer() {
    if (approvalTimer) { clearInterval(approvalTimer); approvalTimer = null; }
  }
  function showNextApproval() {
    if (approvalShowingId || !approvalQueue.length) return;
    const item = approvalQueue[0];
    approvalShowingId = item.approvalId;
    const tier = approvalTier(item);
    const card = $("approvalCard");
    card.setAttribute("data-tier", String(tier));
    card.classList.toggle("danger", tier >= 3);
    card.classList.toggle("tier-1", tier === 1);
    $("approvalText").textContent = scrub(state.lang === "bn" ? (item.descriptionBn || item.description) : item.description) || t("approval_default");
    const target = scrub(item.target || "");
    $("approvalTarget").textContent = target;
    $("approvalTarget").classList.toggle("hidden", !target);
    const meta = $("approvalMeta");
    if (meta) {
      meta.textContent = t("approval_tier", { n: tier });
      meta.classList.add("hidden");
    }
    const cons = $("approvalConsequence");
    if (cons) {
      const text = scrub(state.lang === "bn"
        ? (item.consequenceBn || item.consequence) : item.consequence);
      cons.textContent = text;
      cons.classList.add("hidden");
    }
    const rev = $("approvalReversible");
    if (rev) {
      const text = typeof item.reversible === "boolean"
        ? t(item.reversible ? "approval_reversible" : "approval_irreversible")
        : scrub(typeof item.reversible === "string" ? item.reversible : "");
      rev.textContent = text;
      rev.classList.add("hidden");
    }
    const approveBtn = $("btnApprove");
    if (approveBtn) {
      approveBtn.textContent = t(item._local ? "confirm_allow" : "allow");
      approveBtn.classList.toggle("danger-btn", tier >= 3);
    }
    renderApprovalQueueCount();
 // One clear card only: shadow/evidenceLine duplicates the ask.
    const statusCard = $("statusCard"); if (statusCard) statusCard.classList.add("hidden");
    card.classList.remove("hidden");
 forceExpand(); // Allow/Deny never hidden in voice pill
 // Backend approvals auto-cancel on their expiry (default 30s);
 // local confirms wait for the user. Focus the CARD (not a
 // button): Enter = Allow only while the confirmation has focus
 // and only for tier 1/2 — tier 3 is click-only. Esc = Deny.
 // Chat Enter can never decide by accident.
    const hint = $("approvalHint");
    clearApprovalTimer();
    if (item._local && !item.expiresInSec) {
      if (hint) hint.textContent = t(tier >= 3
        ? "approval_hint_click_no_timer" : "approval_hint_no_timer");
    } else {
      let remain = Math.min(30, Math.max(1, Number(item.expiresInSec) || 30));
      const paintHint = () => {
        if (hint) hint.textContent = t(tier >= 3
          ? "approval_hint_click" : "approval_hint", { n: remain });
      };
      paintHint();
      approvalTimer = setInterval(() => {
        remain -= 1;
        paintHint();
        if (remain <= 0) {
          clearApprovalTimer();
          showToast(t("approval_timeout"));
 decideApproval(false); // timeout = cancel, answer reaches backend
        }
      }, 1000);
    }
    try { card.focus({ preventScroll: true }); } catch (e) {}
  }
  let decidingApproval = false;
  async function decideApproval(approve) {
 if (decidingApproval) return {}; // double-click guard
    decidingApproval = true;
    try { return await decideApprovalInner(approve); }
    finally { decidingApproval = false; }
  }
  async function decideApprovalInner(approve) {
    const item = approvalQueue[0];
    if (!item) return {};
    clearApprovalTimer();
    if (item._local) {
 // Local confirm: no backend call, no toast — just the answer.
      approvalQueue.shift();
      approvalShowingId = "";
      $("approvalCard").classList.add("hidden");
      if (item._confirmResolve) item._confirmResolve(!!approve);
      focusComposer();
      showNextApproval();
      return { ok: !!approve };
    }
 // card leaves IMMEDIATELY on Allow/Cancel. Backend
 // work (update download/install) can take minutes; the card
 // must not float while it runs. Re-queue only if send fails.
    approvalQueue.shift();
    approvalShowingId = "";
    $("approvalCard").classList.add("hidden");
    overlay("clear");
    showToast(t(approve ? "approved" : "denied"));
    focusComposer();
    let result = null;
    for (let attempt = 0; attempt < 2 && result === null; attempt++) {
      result = await api("/api/approve", "POST", {
        approvalId: item.approvalId, approve: !!approve
      }).catch(() => null);
    }
    if (result === null) {
      showToast(t("approval_send_failed"));
      approvalQueue.unshift(item);
      showNextApproval();
      return {};
    }
    if (item) {
      if (result && !result.ok && (result.messageBn || result.error)) {
 // Expired/cancelled is not a denial — show the real reason.
        appendMessage(pickMsg(result) || scrub(result.error), "orbital");
        showToast(pickMsg(result) || scrub(result.error));
      }
      if (result && (result.message || result.messageBn)) appendMessage(pickMsg(result), "orbital");
 if (result && result.nextApproval) queueApproval(result.nextApproval); // chained
      if (result && Array.isArray(result.approvals)) result.approvals.forEach(queueApproval);
      if (item._resolve) item._resolve(result);
    }
    showNextApproval();
    return result;
  }
  function resolveApproval(approve) { decideApproval(approve); }

  async function handleApproval(data) {
    if (!data || !data.needsApproval || !data.approvalId) return data;
    overlayTarget(data);
    return new Promise((resolve) => {
      queueApproval({
        approvalId: data.approvalId, description: data.description,
        descriptionBn: data.descriptionBn, target: data.target || "",
        tier: data.tier, consequence: data.consequence,
        consequenceBn: data.consequenceBn, reversible: data.reversible,
        expiresInSec: data.expiresInSec, _resolve: resolve
      });
    });
  }

 // Live screen option removed (v7.28.3 user rule): no Live menu,
 // no screen stream panel. Screenshot capture for brains remains.
  function renderLiveState() { renderPrivacyLens(); renderNav(); }
  function refreshLiveStream() {}
  function setLiveStream() { state.live = false; }
  async function stopLive() { state.live = false; }

 // ---------- attachments ----------
  function fmtSize(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + " B";
    if (n < 1048576) return (n / 1024).toFixed(1) + " KB";
    if (n < 1073741824) return (n / 1048576).toFixed(1) + " MB";
    return (n / 1073741824).toFixed(2) + " GB";
  }
  function renderAttachments() {
    const box = $("attachChips");
    if (!box) return;
    box.replaceChildren();
    box.classList.toggle("hidden", !attachments.length);
    attachments.forEach((a) => {
      const chip = document.createElement("span");
      chip.className = "attach-chip";
      if (a.kind === "video") {
        const vd = document.createElement("video");
        vd.src = "/api/files/" + encodeURIComponent(a.id) + "/preview";
        vd.muted = true; vd.preload = "metadata"; vd.playsInline = true;
        vd.className = "attach-chip-video";
        chip.appendChild(vd);
      }
      if (a.kind === "image") {
        const im = document.createElement("img");
        im.src = "/api/files/" + encodeURIComponent(a.id) + "/preview";
        im.alt = "";
        chip.appendChild(im);
      }
 // NOTE: never name this `t` — it shadowed the i18n t() and
 // crashed chip rendering on x.title = t("remove").
      const label = document.createElement("span");
      label.className = "attach-chip-label";
      label.textContent = [a.name || "", fmtSize(a.size), a.type || ""]
        .filter(Boolean).join(" \u00b7 ");
      label.title = label.textContent;
      chip.appendChild(label);
      const x = document.createElement("button");
      x.type = "button";
      x.textContent = "\u00d7";
      x.title = t("remove");
      x.setAttribute("aria-label", t("remove") + (a.name ? ": " + a.name : ""));
      x.addEventListener("click", async () => {
        attachments = attachments.filter((z) => z.id !== a.id);
        renderAttachments();
        try {
          await fetch("/api/files/" + encodeURIComponent(a.id), {
            method: "DELETE", credentials: "same-origin",
            headers: { "X-Orbital-CSRF": state.csrf }
          });
        } catch (e) {}
      });
      chip.appendChild(x);
      box.appendChild(chip);
    });
  }
  async function uploadFiles(files) {
    if (!files || !files.length) return;
    if (state.mode === "orb" || state.mode === "pill") setMode("ask");
    $("chatForm").classList.remove("hidden");
    const total = Array.from(files).reduce((n, f) => n + (f.size || 0), 0);
    if (total > 5 << 20) showToast(t("uploading") + " " + fmtSize(total));
    const fd = new FormData();
    Array.from(files).slice(0, 20).forEach((f) => fd.append("files", f));
    try {
      const r = await fetch("/api/files", {
        method: "POST", credentials: "same-origin",
        headers: { "X-Orbital-CSRF": state.csrf }, body: fd
      });
      const d = await r.json().catch(() => ({}));
      if (d.files) {
        attachments = attachments.concat(d.files);
        renderAttachments();
      }
      if (!d.ok) showToast(pickMsg(d) || pickError(d.error) || t("upload_failed"));
    } catch (e) { showToast(t("upload_failed")); }
  }
 // Clear only the attachments that were actually sent; anything
 // attached while the reply was in flight stays for the next send.
  function clearSentAttachments(ids) {
    if (!ids || !ids.length) return;
    attachments = attachments.filter((a) => ids.indexOf(a.id) === -1);
    renderAttachments();
  }


 // File Muse sent back (generated song/image/video/doc): playable
 // in chat + download. Same store/preview routes as attachments.
  function renderReplyFiles(div, files) {
    if (!div || !Array.isArray(files) || !files.length) return;
    files.forEach((f) => {
      if (!f || !f.id) return;
      const box = document.createElement("div");
      box.className = "reply-file";
      const src = "/api/files/" + encodeURIComponent(f.id) + "/preview";
      if (f.kind === "audio") {
        const au = document.createElement("audio");
        au.controls = true; au.preload = "metadata"; au.src = src;
        box.appendChild(au);
      } else if (f.kind === "video") {
        const vd = document.createElement("video");
        vd.controls = true; vd.preload = "metadata"; vd.playsInline = true; vd.src = src;
        box.appendChild(vd);
      } else if (f.kind === "image") {
        const im = document.createElement("img");
        im.src = src; im.alt = f.name || "";
        box.appendChild(im);
      }
      const row = document.createElement("div");
      row.className = "reply-file-row";
      const label = document.createElement("span");
      label.textContent = [f.name || "", fmtSize(f.size)].filter(Boolean).join(" \u00b7 ");
      label.title = label.textContent;
      const dl = document.createElement("a");
      dl.href = "/api/files/" + encodeURIComponent(f.id) + "/download";
      dl.setAttribute("download", f.name || "");
      dl.textContent = t("download");
      row.appendChild(label); row.appendChild(dl);
      box.appendChild(row);
      const acts = div.querySelector(".msg-actions");
      if (acts) div.insertBefore(box, acts); else div.appendChild(box);
    });
  }

 // ---------- doctor (Settings self-check) ----------
  let doctorData = null;
  let doctorLoading = false;
  function doctorDetail(c) {
    const raw = scrub(c && c.detail);
    if (!raw) return "";
    const exact = {
      "found": "doctor_found", "not installed": "doctor_not_installed",
      "running": "doctor_running",
      "stopped \u2014 press Resume": "doctor_stopped"
    };
    if (exact[raw]) return t(exact[raw]);
    if (c.name === "Control mode") {
      const parts = raw.split("/").map((x) => x.trim());
      const mode = t("control_" + parts[0]);
      const safety = parts[1] ? parts[1].replace(/^safety\s+/, "") : "";
      const safetyLabel = safety ? t("safety_" + safety) : "";
      return [mode !== "control_" + parts[0] ? mode : parts[0],
        safetyLabel && safetyLabel !== "safety_" + safety ? safetyLabel : safety]
        .filter(Boolean).join(" / ");
    }
    if (c.name === "Share scope") {
      const label = t("share_" + raw);
      return label !== "share_" + raw ? label : raw;
    }
    if (c.name === "Brain") return brainDisplayName({ id: raw }, false);
 return raw; // version / screen size / memory numbers
  }
  function renderDoctor() {
    const btn = $("btnDoctor"), out = $("doctorResult");
    if (!out) return;
    if (btn) {
      btn.disabled = doctorLoading;
      btn.setAttribute("aria-busy", doctorLoading ? "true" : "false");
      btn.textContent = doctorLoading ? t("doctor_checking") : t("doctor");
    }
    if (doctorLoading) { out.textContent = t("doctor_checking"); return; }
 if (!doctorData) return; // leave idle/empty until first run
    const checks = doctorData.checks || [];
    if (!checks.length) { out.textContent = t("error_generic"); return; }
    out.textContent = checks.map((c) => {
      const name = state.lang === "bn" ? (c.nameBn || c.name) : (c.name || c.nameBn);
      const detail = doctorDetail(c);
      return (c.ok ? "\u2713 " : "\u2717 ") + name + (detail ? ": " + detail : "");
    }).join(" \u00b7 ");
  }
  async function runDoctor() {
    if (doctorLoading) return;
    doctorLoading = true;
    renderDoctor();
    try {
      doctorData = await api("/api/doctor", "GET");
      if (orb && orb.pulse) orb.pulse(doctorData && doctorData.ok ? "success" : "error");
    } catch (e) {
      doctorData = { checks: [] };
    } finally {
      doctorLoading = false;
      renderDoctor();
    }
  }

 // Undo/Replay are backend meta commands: ALWAYS /api/chat (never
 // the selected LLM/Muse brain, which would just chat about it),
 // with a Bangla bubble + Bangla command in Bangla UI so the
 // reply comes back in Bangla too. Attachments are not consumed.
  function sendMetaCommand(kind) {
    const bn = state.lang === "bn";
    const command = kind === "undo"
      ? (bn ? "\u0986\u09a8\u09cd\u09a1\u09c1 \u0995\u09b0\u09cb" : "undo last")
      : (bn ? "\u0986\u09ac\u09be\u09b0 \u0995\u09b0\u09cb" : "replay last");
    return sendChat(command, {
      forceChat: true, noAttachments: true,
      displayText: t(kind === "undo" ? "undo_last" : "replay_last")
    });
  }

 // ---------- chat (voice and text share this session) ----------

 // Streaming reveal: reply text appears progressively like Muse
 // chat (word chunks, ~25ms), never one sudden block.
  function streamReveal(el, text) {
    if (!el) return;
    const words = String(text || "").split(/(\s+)/);
    let i = 0, shown = "";
    let span = el.querySelector(".msg-text");
    if (!span) { span = document.createElement("span"); span.className = "msg-text"; el.prepend(span); }
    span.textContent = "";
    const step = () => {
      const n = Math.min(words.length, i + 6);
      shown = words.slice(0, n).join("");
      span.textContent = shown;
      i = n;
      const stream = $("chatStream");
      if (stream) stream.scrollTop = stream.scrollHeight;
      if (i < words.length) setTimeout(step, 25);
    };
    step();
  }

  function appendMessage(text, who) {
    const stream = $("chatStream");
    const div = document.createElement("div");
    div.className = "msg " + (who === "user" ? "user" : "orbital");
    const textSpan = document.createElement("span");
    textSpan.className = "msg-text";
    textSpan.textContent = String(text == null ? "" : text);
    div.appendChild(textSpan);
 // Labelled message actions (big/expanded): Copy + Read aloud
 // for Orbital, Edit (= re-run) for own messages.
    const raw = String(text == null ? "" : text);
    if (raw) {
      const acts = document.createElement("div");
      acts.className = "msg-actions";
      const mk = (key, fn) => {
        const b = document.createElement("button");
        b.type = "button"; b.className = "msg-action";
        b.textContent = t(key);
        b.addEventListener("click", () => fn(raw));
        acts.appendChild(b);
      };
      if (who === "user") {
        mk("msg_edit", (txt) => { $("chatInput").value = txt; $("chatInput").focus(); });
      } else {
        mk("msg_copy", (txt) => {
          if (navigator.clipboard) navigator.clipboard.writeText(txt).catch(() => {});
          showToast(t("connect_copied"), true);
        });
        mk("msg_read_aloud", (txt) => speak(txt));
      }
      div.appendChild(acts);
    }
    stream.appendChild(div);
    if (who === "user") renderRecents(); // sidebar Recents stay truthful
 // Ask-only/pill: latest Orbital reply shows as the pill line, so
 // the user never has to expand just to read the answer.
    if (who !== "user" && state.mode !== "expanded" && state.mode !== "big") {
      const txt = String(text == null ? "" : text);
      setInterim(txt.length > 140 ? txt.slice(0, 140) + "\u2026" : txt);
    }
 while (stream.children.length > 30) stream.removeChild(stream.firstChild); // slim DOM
 // chat has no own scrollbar — the panel is the one scroll
 // area. Follow new messages only if chat is already in view, so
 // reading Settings below is never yanked away.
    if (state.mode === "big" && !state.chatHistoryHidden) {
 stream.scrollTop = stream.scrollHeight; // big: chatStream only scroll
    }
    const panel = $("expanded");
    if (panel && state.mode === "expanded" && !state.chatHistoryHidden) {
      const pr = panel.getBoundingClientRect();
      const sr = stream.getBoundingClientRect();
      if (sr.bottom > pr.top && sr.top < pr.bottom + 160) {
        div.scrollIntoView({ block: "nearest" });
      }
    }
    return div;
  }

 // Short spoken reply. Resolves when playback ends (or fails silently).
  function speak(text) {
    const gen = ++speakGen;
    return new Promise(async (resolve) => {
      if (!text) return resolve();
 // Never overlap two replies: cut the previous one first.
      if (speakAudio) { try { speakAudio.pause(); } catch (e) {} speakAudio = null; }
      if (speakFinish) speakFinish();
 // Mic gate: never listen while Orbital is talking.
      speaking = true;
      lastSpokenText = String(text);
 if (state.recording && !state.liveVoice) cancelRecording(); // Live call: mic stays open for barge-in
      let done = false, blobUrl = "";
      const finish = () => {
        if (!done) {
          done = true;
          if (blobUrl) { try { URL.revokeObjectURL(blobUrl); } catch (e) {} blobUrl = ""; }
 // A stale reply ending must not clear a newer reply's gate.
          if (gen === speakGen) {
            speaking = false;
 lastSpeakEndedAt = Date.now(); // echo cooldown starts now
          }
          if (speakFinish === finish) speakFinish = null;
          resolve();
        }
      };
      speakFinish = finish;
      setTimeout(() => { if (gen === speakGen) finish(); }, 30000);
      try {
        const res = await fetch("/api/voice/speak", {
          method: "POST",
          credentials: "same-origin",
          headers: {
            "Content-Type": "application/json",
            "X-Orbital-CSRF": state.csrf
          },
          body: JSON.stringify({ text: String(text).slice(0, 600), lang: state.lang })
        });
        if (!res.ok) return finish();
 // Stopped/interrupted/timed out while TTS was fetching:
 // never start playing after the user already cut speech.
        if (done || gen !== speakGen) return finish();
        const ctype = res.headers.get("Content-Type") || "";
        let src = "";
        if (ctype.indexOf("audio") !== -1) {
          blobUrl = URL.createObjectURL(await res.blob());
          src = blobUrl;
        } else if (ctype.indexOf("application/json") !== -1) {
          const data = await res.json().catch(() => ({}));
          if (done || gen !== speakGen) return finish();
 if (data && data.ok === false && data.message) showToast(scrub(data.message)); // TTS / no Bangla voice
          if (data && data.audioBase64) src = "data:audio/wav;base64," + data.audioBase64;
        }
        if (!src || done || gen !== speakGen) return finish();
        setStatus("status_speaking", "speaking");
        speakAudio = new Audio(src);
        speakAudio.onended = finish;
        speakAudio.onerror = finish;
        await speakAudio.play().catch(finish);
      } catch (e) { finish(); }
    });
  }

 // Interrupt whatever is running so a new command can steer.
  async function interruptCurrent() {
    chatGen++;
 liveSpeakGen++; liveSpeakQueue = []; // queued sentences die with the turn
    if (chatAbort) { try { chatAbort.abort(); } catch (e) {} chatAbort = null; }
    if (speakAudio) { try { speakAudio.pause(); } catch (e) {} speakAudio = null; }
    if (speakFinish) speakFinish();
    if (approvalResolver) resolveApproval(false);
    overlay("clear");
    state.busy = false;
 // Steering interrupt is local only; /api/stop is the latch (Stop btn).
    await api("/api/voice/stop", "POST", {}).catch(() => {});
  }

 // Stop toggles to Resume IN THE SAME PLACE (pill icon and
 // panel action button) — no separate Resume pill on top.
  function renderStopToggle() {
    const pill = $("btnStopPill"), act = $("btnStop"), label = $("stopLabel");
    if (pill) {
      pill.classList.toggle("resume", !!state.stopped);
      pill.classList.toggle("danger", !state.stopped);
      pill.setAttribute("aria-label", state.stopped ? t("resume") : t("btn_stop"));
      const si = pill.querySelector(".stop-icon"), ri = pill.querySelector(".resume-icon");
      if (si) si.classList.toggle("hidden", !!state.stopped);
      if (ri) ri.classList.toggle("hidden", !state.stopped);
    }
    if (act) { act.classList.toggle("danger", !state.stopped); act.classList.toggle("resume", !!state.stopped);
      act.setAttribute("aria-label", state.stopped ? t("resume") : t("btn_stop"));
      const asi = act.querySelector(".stop-icon"), ari = act.querySelector(".resume-icon");
      if (asi) asi.classList.toggle("hidden", !!state.stopped);
      if (ari) ari.classList.toggle("hidden", !state.stopped); }
    if (label) label.textContent = state.stopped ? t("resume") : t("btn_stop");
    if (pill) pill.setAttribute("aria-pressed", state.stopped ? "true" : "false");
    if (act) act.setAttribute("aria-pressed", state.stopped ? "true" : "false");
  }
  function onStopToggle() {
    if (state.stopped) ensureResumed(); else onStop();
  }

 // Explicit user action (typed/sent/tapped) resumes a stopped Orbital.
  async function ensureResumed() {
    if (!state.stopped) return;
    await api("/api/resume", "POST", {}).catch(() => {});
    state.stopped = false;
 state.voicePaused = false; // Paused never lingers after Resume
    renderStopToggle();
    renderVoiceState();
    setStatus("status_ready", "idle");
 pollConnect(); // connection was kept; refresh 
 setTimeout(startWakeIfEnabled, 800); // wake resumes after Resume
  }

 // Incremental SSE line parser: feed the growing buffer, get back
 // complete events plus the partial tail to keep for the next chunk.
  function llmSSEEvents(buffer) {
    const events = [];
    let rest = String(buffer || "");
    let idx;
    while ((idx = rest.indexOf("\n")) !== -1) {
      const line = rest.slice(0, idx).replace(/\r$/, "");
      rest = rest.slice(idx + 1);
      if (line.indexOf("data:") !== 0) continue;
      const payload = line.slice(5).trim();
      if (!payload || payload === "[DONE]") continue;
      try { events.push(JSON.parse(payload)); } catch (e) { /* garbled line: skip */ }
    }
    return { events: events, rest: rest };
  }

 // Local LLM streaming chat. Same AbortController as normal chat,
 // so Stop / interruptCurrent abort the stream mid-answer.
  async function streamChatLLM(text, voice, signal, onToken, attachmentIds) {
    const res = await fetch("/api/chat/stream", {
      method: "POST",
      credentials: "same-origin",
      headers: {
        "Content-Type": "application/json",
        "X-Orbital-CSRF": state.csrf
      },
      body: JSON.stringify({ text: text, voice: !!voice, attachmentIds: attachmentIds || [] }),
      signal: signal
    });
    if (!res.ok) {
      const d = await res.json().catch(() => ({}));
      const e = new Error("stream failed"); e.data = d; throw e;
    }
    let done = null, streamError = null, buffer = "";
    const handle = (ev) => {
      if (!ev || typeof ev !== "object") return;
      if (ev.type === "token" && ev.text) onToken(String(ev.text));
      else if (ev.type === "done") done = ev.response || {};
      else if (ev.type === "error") streamError = ev;
    };
    if (res.body && typeof res.body.getReader === "function") {
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      for (;;) {
 const chunk = await reader.read(); // Stop/interrupt aborts here
        if (chunk.done) break;
        buffer += decoder.decode(chunk.value, { stream: true });
        const parsed = llmSSEEvents(buffer);
        buffer = parsed.rest;
        parsed.events.forEach(handle);
        if (done || streamError) { try { reader.cancel(); } catch (e) {} break; }
      }
      buffer += decoder.decode();
    } else {
      buffer = await res.text();
    }
    if (buffer.trim()) llmSSEEvents(buffer + "\n").events.forEach(handle);
    if (streamError) { const e = new Error("stream error"); e.data = streamError; throw e; }
    if (!done) { const e = new Error("stream incomplete"); e.incomplete = true; throw e; }
    return done;
  }

  async function sendChat(text, opts) {
    opts = opts || {};
    if (opts.live === undefined) opts.live = !!state.liveVoice;
    let clean = String(text || "").trim();
 // Snapshot attachments for THIS send; cleared after a
 // successful send, kept on error so Retry can resend them.
    const sentAttachments = opts.noAttachments ? [] : attachments.slice();
    const sentIds = sentAttachments.map((a) => a.id);
    if (!clean && sentAttachments.length) clean = t("attach_read_prompt");
    if (!clean) return;
    const displayText = opts.displayText || clean;
    hideError();
 if (!opts.fromVoice) state.voicePaused = false; // typed send: Paused must not linger
    await ensureResumed();
 if (state.busy) await interruptCurrent(); // steer: stop current, run new
    if (state.recording && !opts.fromVoice && !state.liveVoice) cancelRecording();
    overlay("clear");
    appendMessage(displayText, "user");
    if (opts.fromVoice) setInterim(displayText);
    const gen = ++chatGen;
    chatAbort = typeof AbortController !== "undefined" ? new AbortController() : null;
    state.busy = true;
 // working shrink: a long computer action gets the big
 // window out of the way (pill, Stop reachable); quick chat
 // replies stay in big. Restored in finally if it shrank.
 // user fix: never shrink/flicker away while the brain
 // works. Stay in the same window; focus returns to composer.
    let workingTimer = null;
    setStatus("status_thinking", "thinking");
 // show which AI provider/model is being asked, so it is
 // visible that the text really goes there.
    const selBrain = opts.forceChat ? "orbital"
      : state.brainSelector && state.brainSelector.selection;
    const llmOption = selBrain === "llm"
      ? ((state.brainSelector.options || []).find((o) => o.id === "llm") || {})
      : null;
    const activeAI = selBrain === "muse"
      ? { name: t("brain_muse"), model: "" }
      : selBrain === "llm"
        ? { name: t("brain_llm"), model: prettyModel(llmOption.model || "") }
        : selBrain && selBrain !== "orbital"
          ? (state.aiProviders || []).find((p) => p.id === selBrain)
          : null;
    let thinkingEl = null;
    let streamEl = null, streamed = "";
    let liveReplySeen = 0, liveReplyRest = "";
    if (opts.live && state.liveVoice) {
      liveSetPhase("thinking"); liveQueuedSentences = new Set();
      renderLiveVoice();
    }
    if (activeAI && selBrain !== "muse") {
      thinkingEl = appendMessage(
        (activeAI.name || activeAI.id) + (activeAI.model ? " (" + activeAI.model + ")" : "") + t("thinking_suffix"),
        "orbital");
      thinkingEl.classList.add("thinking");
 // Local LLM: the thinking bubble becomes the live answer bubble.
      if (selBrain === "llm") { streamEl = thinkingEl; streamEl.classList.add("streaming"); }
    }
    let ok = false;
    let stepsAllDone = false;
    try {
      let data;
      if (selBrain === "llm") {
        data = await streamChatLLM(clean, !!opts.fromVoice,
          chatAbort ? chatAbort.signal : undefined, (tok) => {
            streamed += tok;
            if (streamEl) {
              streamEl.classList.remove("thinking");
 streamEl.textContent = streamed; // textContent only, never markup
              if (state.mode !== "expanded" && state.mode !== "big") {
                setInterim(streamed.length > 140 ? "…" + streamed.slice(-140) : streamed);
              }
            }
 // speak complete reply sentences while the model
 // is still generating (validated action runs after).
            if (opts.live && state.liveVoice) {
              const replySoFar = extractReplySoFar(streamed);
              if (replySoFar.length > liveReplySeen) {
                const parts = splitSentences(
                  liveReplyRest + replySoFar.slice(liveReplySeen), false);
                liveReplyRest = parts.rest;
                liveReplySeen = replySoFar.length;
                parts.sentences.forEach((sent) => liveEnqueueSpeak(sent));
              }
            }
          }, sentIds);
      } else {
        data = await api("/api/chat", "POST", { text: clean, voice: !!opts.fromVoice, attachmentIds: sentIds },
          chatAbort ? chatAbort.signal : undefined);
      }
      if (gen !== chatGen) return;
 clearSentAttachments(sentIds); // sent: chips clear, next send is clean
      updateTaskState(data);
      let reply = data && data.reply ? String(data.reply) : streamed;
      if (data && data.pendingMuseId) {
 // ONE queue line (count+state+age), no waiting bubble.
 // The reply appends as a normal bubble when it arrives.
        if (thinkingEl && !streamEl) thinkingEl.remove();
        museWaiting[data.pendingMuseId] =
          { state: "waiting", ageSec: 0, seenAt: Date.now() };
        delete queueClearedIds[data.pendingMuseId];
        renderQueueStatus();
        if (state.mode !== "expanded" && state.mode !== "big") {
          setInterim(reply || t("brain_muse_waiting"));
        }
        thinkingEl = null;
      } else if (thinkingEl && !streamEl) thinkingEl.remove();
      if (reply && !(data && data.pendingMuseId)) {
        const el = streamEl || appendMessage(reply, "orbital");
        if (streamEl) {
          el.classList.remove("thinking");
 el.textContent = reply; // final answer replaces streamed text
          if (state.mode !== "expanded" && state.mode !== "big") {
            setInterim(reply.length > 140 ? reply.slice(0, 140) + "…" : reply);
          }
        }
        const providerName = data.provider || (selBrain === "llm" ? t("brain_llm") : "");
        const providerModel = data.model ||
          (selBrain === "llm" ? prettyModel(llmOption.model || "") : "");
        if (providerName) {
          const tag = document.createElement("div");
          tag.className = "msg-provider";
          tag.textContent = "— " + providerName + (providerModel ? " · " + providerModel : "");
          el.appendChild(tag);
        }
      } else if (streamEl && !streamed) streamEl.remove();
      const drewCircle = overlayTarget(data, reply);
      if (!drewCircle && data && Array.isArray(data.steps) &&
          data.steps.some((st) => st && st.status === "guide")) {
 // Note only when there is no circle: the overlay holds one
 // command, so a note after a circle would replace it.
        overlay("note", { x: 0.5, y: 0.12, text: reply });
      }
      while (data && data.needsApproval && gen === chatGen) {
        data = await handleApproval(data);
        if (gen !== chatGen) return;
        if (data && data.reply) {
          reply = String(data.reply);
          appendMessage(reply, "orbital");
          overlayTarget(data, reply);
 updateTaskState(data); // Shadow -> Live/Done
        }
      }
      stepsAllDone = !!(data && Array.isArray(data.steps) && data.steps.length &&
        !data.needsApproval && !data.pendingMuseId &&
        data.steps.every((st) => st && st.status === "done"));
      ok = true;
      if (!opts.live) setStatus("status_ready", state.live ? "live" : "idle");
      const speakText = data && data.pendingMuseId ? String(data.speakText || "") : reply;
      if (opts.live && state.liveVoice) {
        if (data && data.pendingMuseId) {
 // Muse relay is near-live, never fake-instant: short spoken
 // ack, honest Waiting state, reply spoken when it arrives.
          liveWaitingMuseId = data.pendingMuseId;
          if (speakText) liveEnqueueSpeak(speakText);
          await liveSpeakDrain();
          if (gen !== chatGen) return;
          if (state.liveVoice && liveWaitingMuseId === data.pendingMuseId) {
            liveSetPhase("waiting");
            setStatus("status_live_waiting", "thinking");
            renderLiveVoice();
          }
        } else {
          if (liveReplyRest.trim()) {
            liveEnqueueSpeak(liveReplyRest.trim()); liveReplyRest = "";
          }
          if (speakText) {
            splitSentences(speakText, true).sentences
              .forEach((sent) => liveEnqueueSpeak(sent));
          }
          await liveSpeakDrain();
          if (gen !== chatGen) return;
        }
      } else if (speakText && (state.voiceSession || state.config.voiceEnabled)) {
        await speak(speakText);
        if (gen !== chatGen) return;
        setStatus("status_ready", state.live ? "live" : "idle");
      }
    } catch (e) {
      if (streamEl) streamEl.classList.remove("thinking");
      if (gen !== chatGen || (e && e.name === "AbortError")) return;
      const msg = e && e.data ? (pickMsg(e.data) || pickError(e.data.error)) : "";
      if (streamEl && streamed) {
 // Keep the partial answer on screen; say plainly it stopped.
        showToast(msg || t("llm_stream_incomplete"));
        setStatus("status_error", "idle");
        return;
      }
      if (thinkingEl) thinkingEl.remove();
      setTaskUncertainty("status_uncertain_failed",
        taskState ? taskState.phase : "shadow");
      if (msg && selBrain === "llm") showToast(msg);
      showError("error_chat", () => sendChat(clean, opts));
      setStatus("status_error", "idle");
    } finally {
      if (workingTimer) clearTimeout(workingTimer);
      if (gen === chatGen) {
        state.busy = false;
        if (workingRestoreBig) {
          workingRestoreBig = false;
          if (state.mode === "pill" && !state.recording &&
              !state.liveVoice && !approvalShowingId) setMode("big");
        }
        chatAbort = null;
        renderStatus();
        if (!opts.fromVoice && !opts.live) focusComposer();
        if (ok && stepsAllDone && !state.liveVoice) flashVerifyingDone();
        if (opts.live && state.liveVoice) {
 // Live call: straight back to listening (Muse Waiting keeps
 // its honest state; mic stays open either way).
          if (state.livePhase !== "waiting") liveEnterListening();
          else renderLiveVoice();
        } else if (opts.fromVoice && !state.recording) {
 // NO auto-restart after a voice command. Paused/Ready
 // until the user taps Voice again.
          state.voicePaused = true;
          renderVoiceState();
          renderStatus();
        }
      }
    }
  }

 // ---------- voice: setup download (small in-pill progress) ----------

  function renderVoiceState() {
    $("voiceState").textContent = state.liveVoice
      ? t("live_voice_state_" + (state.livePhase === "off" ? "listening" : state.livePhase))
      : state.recording
      ? t("state_recording")
      : (state.voicePaused ? t("state_paused")
        : (state.voiceReady ? t("state_ready") : ""));
    setPressed($("btnVoice"), state.recording && !state.liveVoice);
    renderNav();
    $("voiceSetupMessage").textContent = state.voiceReady
      ? t("voice_download_done") : t("voice_hint");
  }

  function renderVoiceDownload(download) {
    const active = download && download.state &&
      download.state !== "idle" && download.state !== "done" &&
      download.state !== "cancelled";
    $("voiceProgressPill").classList.toggle("hidden", !active);
    $("voiceDownloadBox").classList.toggle("hidden", !active);
    if (!active) return;
    const pct = Math.max(0, Math.min(100, Math.round(Number(download.percent) || 0)));
    $("voiceProgressPillBar").style.width = pct + "%";
    $("voiceProgressPillWrap").setAttribute("aria-valuenow", String(pct));
    $("voiceProgressPillText").textContent = t("voice_downloading_short") + " " + pct + "%";
    $("voiceProgressBar").style.width = pct + "%";
    $("voiceProgressWrap").setAttribute("aria-valuenow", String(pct));
    $("voiceDownloadText").textContent = t("voice_downloading") + " — " + pct + "%";
  }

  function stopVoicePolling() {
    if (voicePollTimer) clearInterval(voicePollTimer);
    voicePollTimer = null;
  }

  function pollVoiceUntilReady() {
    stopVoicePolling();
    voicePollTimer = setInterval(async () => {
      if (voiceInflight || document.hidden) return;
      voiceInflight = true;
      try {
        const vs = unwrapVoice(await api("/api/voice/status", "GET", null, timeoutSignal(4000)));
        applyVoiceStatus(vs);
        const dl = vs && vs.download;
        if (vs && (vs.ready || vs.engineReady)) {
          stopVoicePolling();
          renderVoiceDownload(null);
          showToast(t("voice_download_done"));
 // Auto-resume listening right after one-time setup.
          if (state.pendingLiveStart) {
            state.pendingLiveStart = false;
            startLiveVoice();
          } else if (state.pendingVoiceStart && state.voiceSession && !state.muted) {
            state.pendingVoiceStart = false;
            startRecording();
          } else {
            state.pendingVoiceStart = false;
            setStatus("status_ready", "idle");
          }
        } else if (!dl || dl.state === "cancelled" || dl.state === "failed" || dl.state === "idle") {
          stopVoicePolling();
          renderVoiceDownload(null);
          const wasPending = state.pendingVoiceStart || state.pendingLiveStart;
          state.pendingVoiceStart = false; state.pendingLiveStart = false;
          setStatus("status_ready", "idle");
          if (dl && dl.state === "failed" && wasPending) {
            showError("error_voice", startVoiceSession);
          } else if (dl && dl.state === "cancelled" && !voiceDownloadCancelledByUser && wasPending) {
            showError("error_voice", startVoiceSession);
          }
          voiceDownloadCancelledByUser = false;
        }
      } catch (e) {
        stopVoicePolling();
        showError("error_voice", startVoiceSession);
      } finally { voiceInflight = false; }
    }, 2000);
  }

  function applyVoiceStatus(vs) {
    if (!vs || typeof vs !== "object") return;
    state.voiceReady = typeof vs.ready === "boolean" ? vs.ready : !!vs.engineReady;
    state.voiceStatus = vs;
    const diag = $("voiceDiag");
    if (diag) {
      const d = vs.lastDiag || {};
      diag.textContent = t("diag_model") + ": " + (vs.selected || "—") +
        " • " + (vs.modelVerified ? t("diag_verified") : vs.verifying ? t("diag_verifying") : vs.repairNeeded ? t("diag_repair_needed") : t("diag_not_verified")) +
        " • " + t("diag_engine") + ": " + (vs.engineReady ? t("diag_ready") : t("diag_missing")) +
        " • " + t("diag_lang") + ": " + state.voiceLang +
        (d.seconds ? " • " + t("diag_last") + ": " + Number(d.seconds).toFixed(1) + "s " + t("diag_peak") + " " +
          Math.round((Number(d.peak) || 0) * 100) + "% " + t("diag_via") + " " + (d.engine || "whisper") : "");
    }
    renderVoiceDownload(vs.download);
    renderVoiceState();
  }


 // Returns true when the mic can start now; otherwise the one-time setup
 // runs with in-pill progress and listening auto-resumes when it finishes.
  async function ensureVoiceReady() {
    let vs;
    try {
      vs = unwrapVoice(await api("/api/voice/status", "GET"));
    } catch (e) {
      showError("error_voice", startVoiceSession);
      return false;
    }
    applyVoiceStatus(vs);
    if (vs && vs.download && vs.download.state === "downloading") {
      state.pendingVoiceStart = true;
      setStatus("status_voice_downloading", "thinking");
      pollVoiceUntilReady();
      return false;
    }
    if (!vs || !(typeof vs.ready === "boolean" ? vs.ready : vs.engineReady)) {
 // first Voice tap auto-downloads/repairs (tap = consent),
 // progress in pill, listening auto-resumes. No consent card block.
      const model = (vs && vs.selected) || "small";
      try {
        state.pendingVoiceStart = true;
        setStatus("status_voice_downloading", "thinking");
        const started = unwrapVoice(await api("/api/voice/download", "POST", {
          model: model, consent: true
        }));
        if (started && started.download) renderVoiceDownload(started.download);
        pollVoiceUntilReady();
      } catch (e) {
        state.pendingVoiceStart = false;
        showError("error_voice", startVoiceSession);
        setStatus("status_error", "idle");
      }
      return false;
    }
    return true;
  }

 // ---------- voice: record, waveform, silence endpointing ----------

  const recorder = {
    stream: null, ctx: null, source: null, processor: null,
    analyser: null, chunks: [], sampleRate: 48000,
    timer: null, levelTimer: null,
    speechSeen: false, lastSpeechAt: 0,
 // adaptive threshold: calibrate noise floor, track loudest tick
 // for diagnosis. Constants mirror internal/voice/level.go (tested).
    noiseSamples: [], noiseFloor: 0, maxRms: 0, maxPeak: 0,
    startedAt: 0, diagShown: false,
 // Live interim transcript: overlapping-window partials.
    partialTimer: null, partialInflight: false, partialText: "", partialAbort: null, speechTicks: 0,
    partialGen: 0
  };
 const PARTIAL_STEP_MS = 1100; // chunk cadence (1-2s)
 const PARTIAL_WINDOW_MS = 4000; // overlapping window sent each chunk
  function normalizeWord(w) {
    return String(w || "").toLowerCase().replace(/^[.,!?;:"'()\[\]{}।…]+|[.,!?;:"'()\[\]{}।…]+$/g, "");
  }
 // Mirror of voice.MergeTranscript (Go, tested): dedupe word overlap.
  function mergeTranscript(prev, next) {
    prev = String(prev || "").trim();
    next = String(next || "").trim();
    if (!prev) return next;
    if (!next || prev === next) return prev;
    const pw = prev.split(/\s+/), nw = next.split(/\s+/);
    if (nw.length >= pw.length &&
        pw.every((w, i) => normalizeWord(w) === normalizeWord(nw[i]))) {
      return next;
    }
    const maxOverlap = Math.min(pw.length, nw.length);
    for (let overlap = maxOverlap; overlap > 0; overlap--) {
      let match = true;
      for (let i = 0; i < overlap; i++) {
        if (normalizeWord(pw[pw.length - overlap + i]) !==
            normalizeWord(nw[i])) { match = false; break; }
      }
      if (match) {
        return overlap === nw.length
          ? prev : prev + " " + nw.slice(overlap).join(" ");
      }
    }
    return prev + " " + next;
  }
 // Last PARTIAL_WINDOW_MS of recorded audio as chunk views.
  function partialWindowChunks() {
    const want = Math.floor(recorder.sampleRate * PARTIAL_WINDOW_MS / 1000);
    let total = 0;
    recorder.chunks.forEach((c) => { total += c.length; });
    let skip = Math.max(0, total - want);
    const out = [];
    for (const c of recorder.chunks) {
      if (skip >= c.length) { skip -= c.length; continue; }
      out.push(skip ? c.subarray(skip) : c);
      skip = 0;
    }
    return out;
  }
  async function sendPartial(gen) {
    if (recorder.partialInflight || !state.recording || state.muted ||
        !recorder.speechSeen || gen !== voiceGen) return;
    const chunks = partialWindowChunks();
    if (!chunks.length) return;
    recorder.partialInflight = true;
    try {
      const wav = encodeWav16k(chunks, recorder.sampleRate);
      const ctl = typeof AbortController !== "undefined" ? new AbortController() : null;
      recorder.partialAbort = ctl;
      const deadline = setTimeout(() => { if (ctl) try { ctl.abort(); } catch (e) {} }, 12000);
      const data = await api("/api/voice/transcribe", "POST", {
        audioBase64: bytesToBase64(wav),
        lang: state.voiceLang || "auto",
        partial: true
      }, ctl ? ctl.signal : undefined).finally(() => clearTimeout(deadline));
 // Stale chunk (paused/stopped/finished meanwhile): never revive.
      if (gen !== voiceGen || !state.recording) return;
      const text = String((data && data.text) || "").trim();
      if (text) {
        recorder.partialText = mergeTranscript(recorder.partialText, text);
 // Same-to-same live words in front of the user, while speaking.
        setInterim(recorder.partialText);
      }
    } catch (e) {
      if (gen === voiceGen && state.recording && !recorder.partialText) {
        setInterim(t("error_voice"));
      }
    } finally {
      recorder.partialInflight = false;
    }
  }
  function schedulePartial(gen, first) {
    if (recorder.partialTimer) clearTimeout(recorder.partialTimer);
    recorder.partialTimer = setTimeout(() => {
 if (gen !== voiceGen || !state.recording) return; // stale: no restart
      sendPartial(gen);
      schedulePartial(gen, false);
 }, first ? 500 : PARTIAL_STEP_MS); // first partial ~700ms
  }
  function cancelPartial() {
    if (recorder.partialAbort) { try { recorder.partialAbort.abort(); } catch (e) {} recorder.partialAbort = null; }
  }
 const SILENCE_MS = 950; // pause after speech that ends the utterance
 const MIN_SPEECH_RMS = 0.006, MAX_SPEECH_RMS = 0.02; // fixed: 0.018
 const MIN_SPEECH_PEAK = 0.03, MAX_SPEECH_PEAK = 0.09; // fixed: 0.09
  const NO_SIGNAL_RMS = 0.002;
  function speechThreshold(noiseFloor) {
    let rms = Math.min(MAX_SPEECH_RMS,
      Math.max(MIN_SPEECH_RMS, noiseFloor * 2.5 + 0.004));
    let peak = Math.min(MAX_SPEECH_PEAK, Math.max(MIN_SPEECH_PEAK, rms * 5));
    return { rms: rms, peak: peak };
  }
  function micDiagKey(errName, maxRms, speechSeen) {
    if (errName === "NotFoundError" || errName === "DevicesNotFoundError" ||
        errName === "OverconstrainedError") return "mic_no_device";
    if (errName) return "mic_permission";
    if (speechSeen) return "mic_not_heard";
    if (maxRms < NO_SIGNAL_RMS) return "mic_no_signal";
    return "mic_too_quiet";
  }
  function setMicMeter(rms, isSpeech) {
    const pct = Math.min(100, Math.round(Math.sqrt(Math.max(0, rms)) * 220));
    $("micMeterFill").style.transform = "scaleX(" + (pct / 100) + ")";
    $("micMeter").classList.toggle("speech", !!isSpeech);
    $("micMeter").setAttribute("aria-valuenow", String(pct));
    return pct;
  }

  function renderMute() {
    $("btnMicMute").setAttribute("aria-pressed", state.muted ? "true" : "false");
    $("btnMicMute").setAttribute("aria-label", t(state.muted ? "unmute_aria" : "mute_aria"));
    $("btnMicMute").querySelector(".mute-slash").classList.toggle("hidden", !state.muted);
    renderStatus();
  }
  function setMuted(muted) {
    state.muted = !!muted;
    if (recorder.stream) {
      recorder.stream.getTracks().forEach((tr) => { tr.enabled = !state.muted; });
    }
    if (liveMic.stream) {
      liveMic.stream.getTracks().forEach((tr) => { tr.enabled = !state.muted; });
    }
    if (!state.muted) { recorder.lastSpeechAt = Date.now(); liveMic.lastSpeechAt = Date.now(); }
 renderMute(); // unmute never auto-starts the mic; tap Voice
  }

  let lastWaveLevel = -1;
  let lastWaveAt = 0;
  let smoothWaveLevel = 0;
  function setWaveformLevel(level, force) {
 if (reducedMotion() && !force) level = 0.25; // static bars, no motion
    const now = Date.now();
 // force = teardown reset: throttle/delta must not leave bars raised.
 if (!force && now - lastWaveAt < 80) return; // throttle to ~12fps
 // Skip only once smoothing has converged to the level, so a
 // constant level still decays/attacks to rest instead of
 // freezing part-way raised.
    if (!force && Math.abs(level - smoothWaveLevel) < 0.01) return;
    lastWaveAt = now;
    lastWaveLevel = level;
 // Attack/release: voice onsets jump fast, decay falls gently.
    if (force) smoothWaveLevel = level;
    else smoothWaveLevel += (level - smoothWaveLevel) *
      (level > smoothWaveLevel ? 0.65 : 0.25);
    level = smoothWaveLevel;
    const bars = $("waveform").children;
    for (let i = 0; i < bars.length; i++) {
      const shape = 0.45 + 0.55 * Math.sin((i / (bars.length - 1)) * Math.PI);
      const jitter = 0.75 + 0.25 * Math.sin(Date.now() / 90 + i * 1.7);
      const v = Math.max(0.12, Math.min(1, level * shape * jitter * 1.6));
      bars[i].style.transform = "scaleY(" + v.toFixed(3) + ")";
    }
  }

  async function startRecording() {
    if (state.recording || startingRecording) return;
 if (wakeStream || wakeBusy) suspendWakeForVoice(); // never dual mic
 if (speaking) return; // mic gated while Orbital talks
    const cooldownLeft = 700 - (Date.now() - lastSpeakEndedAt);
    if (lastSpeakEndedAt && cooldownLeft > 0) {
      const gen0 = voiceGen;
      setTimeout(() => {
 // Only the same user-initiated session may proceed; a pause/stop
 // meanwhile (generation bump) cancels this stale callback.
        if (gen0 === voiceGen && state.voiceSession && !state.muted &&
            !state.voicePaused) startRecording();
      }, cooldownLeft + 50);
      return;
    }
    const gen = voiceGen;
    startingRecording = true;
    let stream;
    try {
      if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
        throw Object.assign(new Error("no mic api"), { name: "NotFoundError" });
      }
      if (navigator.mediaDevices.enumerateDevices) {
        const devs = await navigator.mediaDevices.enumerateDevices()
          .catch(() => []);
        const mics = devs.filter((d) => d.kind === "audioinput");
        if (devs.length && !mics.length) {
          throw Object.assign(new Error("no mic"), { name: "NotFoundError" });
        }
      }
      try { window.webkit && window.webkit.messageHandlers.orbital.postMessage("voice-session-start"); } catch (e) {}
      stream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }
      });
    } catch (e) {
      startingRecording = false;
 if (gen !== voiceGen) return; // paused/stopped meanwhile: no stale error
      state.voiceSession = false;
 // Bangla diagnosis: no device vs permission blocked.
      showError(micDiagKey(e && e.name, 0, false), startVoiceSession);
      setStatus("status_error", "idle");
      return;
    }
    startingRecording = false;
    if (gen !== voiceGen || speaking) {
 // Stopped (Esc-Esc) while mic permission was pending: kill tracks.
      stream.getTracks().forEach((tr) => tr.stop());
      return;
    }
    const Ctx = window.AudioContext || window.webkitAudioContext;
 if (!Ctx) { // no WebAudio: never leak a live mic stream
      stream.getTracks().forEach((tr) => tr.stop());
      state.voiceSession = false;
      showError("mic_no_device", startVoiceSession);
      setStatus("status_error", "idle");
      return;
    }
    const ctx = new Ctx();
    if (ctx.resume) ctx.resume().catch(() => {});
    recorder.stream = stream;
    recorder.ctx = ctx;
    recorder.sampleRate = ctx.sampleRate;
    recorder.chunks = [];
    recorder.speechSeen = false;
    recorder.noiseSamples = [];
    recorder.noiseFloor = 0;
    recorder.maxRms = 0;
    recorder.maxPeak = 0;
    recorder.diagShown = false;
    recorder.partialText = "";
    recorder.partialInflight = false;
    recorder.startedAt = Date.now();
    state.voicePaused = false;
    recorder.lastSpeechAt = Date.now();
    recorder.source = ctx.createMediaStreamSource(stream);
    recorder.analyser = ctx.createAnalyser();
    recorder.analyser.fftSize = 512;
    recorder.processor = ctx.createScriptProcessor(4096, 1, 1);
    recorder.processor.onaudioprocess = (ev) => {
      if (!state.muted) {
        recorder.chunks.push(new Float32Array(ev.inputBuffer.getChannelData(0)));
      }
    };
    recorder.source.connect(recorder.analyser);
    recorder.source.connect(recorder.processor);
    recorder.processor.connect(ctx.destination);
    if (state.muted) stream.getTracks().forEach((tr) => { tr.enabled = false; });

    state.recording = true;
    renderVoiceState();
    setInterim(t("listening_live"));
    setStatus("status_listening", "listening");
 schedulePartial(gen, true); // first partial ~700ms, then 1.6s

    const buf = new Uint8Array(recorder.analyser.frequencyBinCount);
    recorder.levelTimer = setInterval(() => {
      if (!state.recording) return;
      recorder.analyser.getByteTimeDomainData(buf);
      let peak = 0, sum = 0;
      for (let i = 0; i < buf.length; i++) {
        const v = (buf[i] - 128) / 128;
        peak = Math.max(peak, Math.abs(v));
        sum += v * v;
      }
      const rms = Math.sqrt(sum / buf.length);
      if (orb) orb.setAudioLevel(state.muted ? 0 : peak);
      setWaveformLevel(state.muted ? 0 : Math.min(1, Math.sqrt(rms) * 2.2 + peak * 0.5));
      if (state.muted) { setMicMeter(0, false); return; }
      const now = Date.now();
 // Calibrate room noise from the first ~5 ticks; the minimum is the
 // floor so speaking immediately cannot raise it (level.go parity).
      if (recorder.noiseSamples.length < 5) {
        recorder.noiseSamples.push(rms);
        recorder.noiseFloor = Math.min(0.01,
          Math.min.apply(null, recorder.noiseSamples));
      }
      recorder.maxRms = Math.max(recorder.maxRms, rms);
      recorder.maxPeak = Math.max(recorder.maxPeak, peak);
      const thr = speechThreshold(recorder.noiseFloor);
      const isSpeech = rms > thr.rms || peak > thr.peak;
 setMicMeter(rms, isSpeech); // live RMS bar in the pill
      if (isSpeech) {
        recorder.speechTicks = (recorder.speechTicks || 0) + 1;
 if (recorder.speechTicks >= 2) recorder.speechSeen = true; // sustained, not a click
        recorder.lastSpeechAt = now;
      } else {
        recorder.speechTicks = 0;
      }
      if (false) {
      } else if (recorder.speechSeen && now - recorder.lastSpeechAt >= SILENCE_MS) {
 finishRecording(); // natural endpoint: pause after speech
      } else if (!recorder.speechSeen && !recorder.diagShown &&
                 now - recorder.startedAt > 6000) {
 // Listening but nothing arriving: say WHY, in Bangla, while still
 // listening — no-signal (wrong/muted mic) vs too-quiet.
        recorder.diagShown = true;
        if (!recorder.partialText) {
          setInterim(t(micDiagKey("", recorder.maxRms, false)));
        }
      }
 }, 140); // battery: was 80ms
    recorder.timer = setTimeout(() => {
      if (!state.recording) return;
      if (recorder.speechSeen) { finishRecording(); return; }
 // 30s of nothing: stop and diagnose instead of silently looping
 // "Listening" forever (photo 2).
      const key = micDiagKey("", recorder.maxRms, false);
      state.voiceSession = false;
      cancelRecording();
      showError(key, startVoiceSession);
      setStatus("status_error", "idle");
 }, 30000); // 30s voice cap
  }

  function teardownMic() {
 cancelPartial(); // cancel-on-final/pause
    if (recorder.partialTimer) clearTimeout(recorder.partialTimer);
    recorder.partialTimer = null;
    if (recorder.timer) clearTimeout(recorder.timer);
    if (recorder.levelTimer) clearInterval(recorder.levelTimer);
    recorder.timer = null;
    recorder.levelTimer = null;
    try {
      if (recorder.processor) recorder.processor.disconnect();
      if (recorder.source) recorder.source.disconnect();
      if (recorder.stream) recorder.stream.getTracks().forEach((tr) => tr.stop());
      if (recorder.ctx) recorder.ctx.close().catch(() => {});
    } catch (e) { /* already closed */ }
    recorder.stream = null;
    recorder.ctx = null;
    if (orb) orb.setAudioLevel(0);
    setWaveformLevel(0, true);
    setMicMeter(0, false);
  }

  function cancelRecording() {
    if (!state.recording) return;
    state.recording = false;
    teardownMic();
    recorder.chunks = [];
    renderVoiceState();
    renderStatus();
  }

  function encodeWav16k(chunks, inRate) {
    let total = 0;
    chunks.forEach((c) => { total += c.length; });
    const merged = new Float32Array(total);
    let off = 0;
    chunks.forEach((c) => { merged.set(c, off); off += c.length; });
    const outRate = 16000;
    const ratio = inRate / outRate;
    const outLen = Math.floor(merged.length / ratio);
    const samples = new Int16Array(outLen);
    for (let i = 0; i < outLen; i++) {
      const pos = i * ratio;
      const i0 = Math.floor(pos);
      const i1 = Math.min(i0 + 1, merged.length - 1);
      const frac = pos - i0;
      let v = merged[i0] * (1 - frac) + merged[i1] * frac;
      v = Math.max(-1, Math.min(1, v));
      samples[i] = v < 0 ? v * 0x8000 : v * 0x7fff;
    }
    const bytes = new Uint8Array(44 + samples.length * 2);
    const view = new DataView(bytes.buffer);
    const writeStr = (o, s) => {
      for (let i = 0; i < s.length; i++) view.setUint8(o + i, s.charCodeAt(i));
    };
    writeStr(0, "RIFF");
    view.setUint32(4, 36 + samples.length * 2, true);
    writeStr(8, "WAVE");
    writeStr(12, "fmt ");
    view.setUint32(16, 16, true);
    view.setUint16(20, 1, true);
    view.setUint16(22, 1, true);
    view.setUint32(24, outRate, true);
    view.setUint32(28, outRate * 2, true);
    view.setUint16(32, 2, true);
    view.setUint16(34, 16, true);
    writeStr(36, "data");
    view.setUint32(40, samples.length * 2, true);
    for (let i = 0; i < samples.length; i++) {
      view.setInt16(44 + i * 2, samples[i], true);
    }
    return bytes;
  }

  function bytesToBase64(bytes) {
    let bin = "";
    const step = 0x8000;
    for (let i = 0; i < bytes.length; i += step) {
      bin += String.fromCharCode.apply(null, bytes.subarray(i, i + step));
    }
    return btoa(bin);
  }

 // Second line of defence: a transcript that is mostly Orbital's own last
 // reply is echo, not a command (short commands are never swallowed).
  function isEchoTranscript(text) {
 // Exact/near-exact match within 6s after TTS ends only.
    if (!lastSpeakEndedAt || Date.now() - lastSpeakEndedAt > 6000) return false;
    const norm = (s) => String(s || "").toLowerCase().replace(/[.,!?;:"'()\[\]{}।…]/g, "").replace(/\s+/g, " ").trim();
    const a = norm(text), b = norm(lastSpokenText);
    if (!a || !b) return false;
    return a === b || (a.length >= 12 && b.indexOf(a) !== -1);
  }
  function isWakeStop(text) {
    const low = " " + String(text || "").toLowerCase().trim() + " ";
    return ["orbital stop", "orbital thamo", "stop orbital", "thamo orbital",
      "অরবিটাল থামো", "থামো অরবিটাল", "orbital bondho", "অরবিটাল বন্ধ"]
      .some((p) => low.indexOf(p) !== -1);
  }

  async function transcribeAndSend(audioBase64, partialText) {
    const gen = ++transcribeGen;
    setStatus("status_transcribing", "thinking");
    try {
      const data = await api("/api/voice/transcribe", "POST", {
        audioBase64: audioBase64,
        lang: state.voiceLang || "auto"
      });
 if (gen !== transcribeGen) return; // stopped meanwhile: drop result
      let text = String((data && data.text) || "").trim();
      if (!text) text = String(partialText || "").trim(); // live words count
      if (!text) {
 // Diagnosis, then Paused — NO auto-restart; user taps Voice.
        state.voicePaused = true;
        showError(micDiagKey("", recorder.maxRms, recorder.speechSeen),
          startVoiceSession);
        setStatus("status_paused", "paused");
        renderVoiceState();
        return;
      }
      if (isWakeStop(text)) { await onStop(); return; }
      if (isEchoTranscript(text)) {
        showToast(t("echo_ignored")); // shown, never silent
        setInterim(t("echo_ignored"));
        state.voicePaused = true;
        setStatus("status_paused", "paused");
        renderVoiceState();
        return;
      }
 // Heard: final transcript shown EDITABLE in the chat box first,
 // status Heard: '...', brief pause, then Working on the (possibly
 // edited) text. Listening -> Heard -> Working, always visible.
      $("chatInput").value = text;
      showAskBox();
      setInterim(t("heard_prefix") + "\u201c" + text + "\u201d");
      setStatus("status_heard", "thinking");
      await new Promise((r) => setTimeout(r, 700));
 if (gen !== transcribeGen) return; // paused/stopped while Heard
      const edited = $("chatInput").value.trim() || text;
      $("chatInput").value = "";
      await sendChat(edited, { fromVoice: true });
    } catch (e) {
 if (gen !== transcribeGen) return; // stopped meanwhile: drop stale error
      state.voicePaused = true;
      const d = (e && e.data) || {};
 if (d.message) { // distinct Bangla: engine/model/audio/timeout/empty
        appendMessage(scrub(d.message), "orbital");
        showToast(scrub(d.message));
        if (d.code === "engine_missing" || d.code === "model_missing" || d.code === "model_corrupt") {
          state.voiceReady = false; renderVoiceState();
        }
      } else showError("error_voice", startVoiceSession);
      setStatus("status_paused", "paused");
      renderVoiceState();
    }
  }

  async function finishRecording() {
    if (!state.recording) return;
    state.recording = false;
 state.voiceSession = false; // silence endpoint ends it: no auto-restart
    const partialText = recorder.partialText;
    teardownMic();
    renderVoiceState();
    const wav = encodeWav16k(recorder.chunks, recorder.sampleRate);
    recorder.chunks = [];
 if (wav.length <= 44 + 3200 && !partialText) { // under ~0.1s of audio
      state.voicePaused = true;
      showError(micDiagKey("", recorder.maxRms, recorder.speechSeen),
        startVoiceSession);
      setStatus("status_paused", "paused");
      renderVoiceState();
      return;
    }
    lastAudioBase64 = bytesToBase64(wav);
    const lastRec = $("lastRecAudio");
 if (lastRec) { // Settings diagnostics: replay last recording
      if (lastRec.src && lastRec.src.indexOf("blob:") === 0) {
        try { URL.revokeObjectURL(lastRec.src); } catch (e) {}
      }
      lastRec.src = URL.createObjectURL(new Blob([wav], { type: "audio/wav" }));
      lastRec.classList.remove("hidden");
    }
    await transcribeAndSend(lastAudioBase64, partialText);
  }

 // Pause toggle (v3.6 bug fix): tapping Voice/orb while recording stops
 // the mic IMMEDIATELY — tracks stopped, generation bumped so no stale
 // callback (partial/cooldown/poll/transcribe) can restart it, status
 // Paused with a clear button state. Tap again to resume. Live words
 // heard so far stay in the chat box, editable, never lost.
  function pauseVoice() {
    if (state.liveVoice) { stopLiveVoice(true); return; }
    voiceGen++;
    transcribeGen++;
    state.voiceSession = false;
    state.pendingVoiceStart = false;
    state.voicePaused = true;
    const heard = recorder.partialText;
 cancelRecording(); // teardownMic stops every track + partial timer
 exitVoicePill(); // back to big/pill where voice started
    if (heard) {
      $("chatInput").value = heard;
      showAskBox();
      setInterim(t("heard_prefix") + "\u201c" + heard + "\u201d");
    } else {
      setInterim("");
    }
    setStatus("status_paused", "paused");
    renderVoiceState();
    renderStatus();
 setTimeout(startWakeIfEnabled, 800); // wake resumes after voice
  }

 // Only called from an explicit user tap path (startVoiceSession);
 // silence/error/reply paths never call this (no auto-restart).
  async function resumeListening() {
    const gen = voiceGen;
    if (!state.voiceSession || state.voicePaused || state.muted ||
        state.recording || state.busy || speaking) return;
    if (state.voiceReady) startRecording();
    else if (await ensureVoiceReady()) {
      if (gen === voiceGen && state.voiceSession && !state.voicePaused) {
        startRecording();
      }
    }
  }

 // Tap orb / Voice: immediately Listening. While Working, this interrupts
 // the current command and listens for the steering command instead.
  async function startVoiceSession() {
 if (state.liveVoice) return; // Live call already listening
    hideError();
    await ensureResumed();
 enterVoicePill(); // big -> compact listening pill
 suspendWakeForVoice(); // manual Voice owns the mic; wake resumes after
    state.voiceSession = true;
    state.voicePaused = false;
    if (state.muted) setMuted(false);
    if (state.recording) return;
    if (state.busy) await interruptCurrent();
 await resumeListening(); // explicit tap only
  }

 // Settings mic test: record 3s with a live level meter, play it
 // back, and grade the level — so "mic not working" is diagnosable in
 // one tap (no device / permission / no signal / too quiet / ok).
  let micTesting = false;
  async function runMicTest() {
    if (micTesting || state.recording) return;
 suspendWakeForVoice(); // mic test owns the mic; wake resumes after
    micTesting = true;
    const btn = $("btnMicTest"), result = $("micTestResult");
    const meter = $("micTestMeter"), fill = $("micTestFill");
    const audio = $("micTestAudio");
    btn.disabled = true;
    result.classList.remove("hidden");
    result.textContent = t("mic_test_recording");
    meter.classList.remove("hidden");
    audio.classList.add("hidden");
    let stream = null, ctx = null;
    try {
      if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
        throw Object.assign(new Error("no mic api"), { name: "NotFoundError" });
      }
      try { window.webkit && window.webkit.messageHandlers.orbital.postMessage("voice-session-start"); } catch (e) {}
      stream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }
      });
      const Ctx = window.AudioContext || window.webkitAudioContext;
      ctx = new Ctx();
      if (ctx.resume) await ctx.resume().catch(() => {});
      const source = ctx.createMediaStreamSource(stream);
      const analyser = ctx.createAnalyser();
      analyser.fftSize = 512;
      const processor = ctx.createScriptProcessor(4096, 1, 1);
      const chunks = [];
      processor.onaudioprocess = (ev) => {
        chunks.push(new Float32Array(ev.inputBuffer.getChannelData(0)));
      };
      source.connect(analyser);
      source.connect(processor);
      processor.connect(ctx.destination);
      const buf = new Uint8Array(analyser.frequencyBinCount);
      let maxRms = 0, maxPeak = 0;
      const t0 = Date.now();
      await new Promise((resolve) => {
        const tick = () => {
          analyser.getByteTimeDomainData(buf);
          let peak = 0, sum = 0;
          for (let i = 0; i < buf.length; i++) {
            const v = (buf[i] - 128) / 128;
            peak = Math.max(peak, Math.abs(v));
            sum += v * v;
          }
          const rms = Math.sqrt(sum / buf.length);
          maxRms = Math.max(maxRms, rms);
          maxPeak = Math.max(maxPeak, peak);
          const pct = Math.min(100, Math.round(Math.sqrt(rms) * 220));
          fill.style.transform = "scaleX(" + (pct / 100) + ")";
          meter.classList.toggle("speech",
            rms > speechThreshold(0).rms || peak > speechThreshold(0).peak);
          if (Date.now() - t0 >= 3000) resolve();
          else setTimeout(tick, 120);
        };
        tick();
      });
      try { processor.disconnect(); source.disconnect(); } catch (e) {}
      const wav = encodeWav16k(chunks, ctx.sampleRate);
      const pct = Math.min(100, Math.round(Math.sqrt(maxRms) * 220));
      const thr = speechThreshold(0);
      if (maxRms > thr.rms || maxPeak > thr.peak) {
        result.textContent = t("mic_test_ok", { pct: pct });
      } else if (maxRms < NO_SIGNAL_RMS) {
        result.textContent = t("mic_test_silent", { pct: pct });
      } else {
        result.textContent = t("mic_test_quiet", { pct: pct });
      }
      if (wav.length > 44) {
        if (audio.src && audio.src.indexOf("blob:") === 0) {
          try { URL.revokeObjectURL(audio.src); } catch (e) {}
        }
        audio.src = URL.createObjectURL(
          new Blob([wav], { type: "audio/wav" }));
        audio.classList.remove("hidden");
 audio.play().catch(() => {}); // controls stay for manual replay
      }
    } catch (e) {
      result.textContent = t(micDiagKey(e && e.name, 0, false));
    } finally {
      if (stream) stream.getTracks().forEach((tr) => tr.stop());
      if (ctx) ctx.close().catch(() => {});
      btn.disabled = false;
      micTesting = false;
    }
  }

  function endVoiceSession() {
    pauseVoice();
  }

  function onOrbTap() {
    if (Date.now() < suppressClickUntil) return;
    if (state.mode === "orb") { setMode(prevSurfacedMode); return; } // pill/big restore
 if (state.recording) pauseVoice(); // tap again = pause, mic off now
    else startVoiceSession();
  }
  function onVoiceButton() {
 if (state.recording) pauseVoice(); // Kotha bolun toggle: pause/resume
    else startVoiceSession();
  }


 // ---------- v7.15 Live Voice: live-call mode, all brains ----------
 // One persistent mic for the whole call (echo cancellation on).
 // Listening -> utterance (900ms silence ends it) -> selected brain
 // decides/acts exactly as instructed -> spoken reply -> listening
 // again, until Live call is tapped off or Stop. Talking while
 // Orbital thinks/speaks/waits barges in: speech stops at once, the
 // current turn is aborted, and the pre-roll ring keeps your first
 // words. Orbital Brain answers instantly; Local LLM sentences are
 // spoken while it still generates, then its validated action runs;
 // provider AI answers then speaks; Muse is near-live via the relay
 // queue (honest Waiting state, reply spoken on arrival). Approval
 // cards still need a tap — Safe Mode is never bypassed by voice.
  const liveMic = {
    stream: null, ctx: null, source: null, analyser: null, processor: null,
    gen: 0, levelTimer: null, partialTimer: null, partialInflight: false,
    partialAbort: null, partialText: "", chunks: [], preRoll: [],
    preRollSamples: 0, sampleRate: 48000, speechSeen: false,
    lastSpeechAt: 0, startedAt: 0, noiseSamples: [], noiseFloor: 0,
    maxRms: 0, speechTicks: 0, bargeTicks: 0, diagShown: false,
    speakStartedAt: 0, thinkingAt: 0
  };
  let liveDrainWaiters = [];
  const LIVE_SILENCE_MS = 750;
 const LIVE_PREROLL_MS = 800; // RAM: shorter pre-roll ring

 // Single-writer session actor: every phase change goes through
 // liveSetPhase; session id + turn epoch make stale async
 // completions (partial/final transcript, TTS, Muse reply, LLM
 // sentences) drop instead of reviving an interrupted turn.
  const LIVE_TRANSITIONS = {
    off: ["listening", "off"],
    listening: ["thinking", "speaking", "listening", "off"],
    thinking: ["speaking", "waiting", "listening", "thinking", "off"],
    speaking: ["listening", "waiting", "thinking", "speaking", "off"],
    waiting: ["listening", "speaking", "thinking", "waiting", "off"]
  };
 const LIVE_SPEAK_QUEUE_CAP = 12; // bounded TTS queue (drop oldest unsent)
  let liveSessionId = 0, liveEpoch = 0, liveCandidateEpoch = -1;
  function liveTransitionAllowed(from, to) {
    return (LIVE_TRANSITIONS[from] || []).indexOf(to) !== -1;
  }
  function liveBoundedPush(queue, item, cap) {
    while (queue.length >= cap) queue.shift();
    queue.push(item);
    return queue.length;
  }
  function liveIsCurrent(sid, epoch) {
    return state.liveVoice && sid === liveSessionId &&
      (epoch === undefined || epoch === liveEpoch);
  }
  function liveSetPhase(to, sid, epoch) {
    if (sid !== undefined && sid !== liveSessionId) return false;
    if (epoch !== undefined && epoch !== liveEpoch) return false;
    if (!liveTransitionAllowed(state.livePhase, to)) return false;
    state.livePhase = to;
    renderLiveVoice();
    return true;
  }
 function liveForceOff() { // Stop/error: new session, all stale dropped
    liveSessionId++; liveEpoch++; liveCandidateEpoch = -1;
    state.livePhase = "off";
  }

  function renderLiveVoice() {
    const on = !!state.liveVoice;
    ["btnLiveVoice", "btnLiveVoicePill"].forEach((id) => {
      const el = $(id); if (!el) return;
      el.classList.toggle("active", on);
      el.setAttribute("aria-pressed", on ? "true" : "false");
    });
    renderNav();
    const st = $("liveVoiceState");
    if (st) {
      st.textContent = on
        ? t("live_voice_state_" + (state.livePhase === "off" ? "listening" : state.livePhase))
        : "";
    }
  }

 // Sentence splitter for spoken replies (EN + Bangla danda). A long
 // unpunctuated tail is chunked so speech can start early.
  function splitSentences(text, final) {
    const s = String(text || "");
    const out = [];
    let start = 0;
    for (let i = 0; i < s.length; i++) {
      const c = s[i];
      if (".!?।…".indexOf(c) === -1) continue;
      if (c === "." && /\d/.test(s[i - 1] || "") && /\d/.test(s[i + 1] || "")) continue;
      const next = s[i + 1];
 if (next && !/\s/.test(next)) continue; // example.com, v7.15
      const sent = s.slice(start, i + 1).trim();
      if (sent.length >= 2) out.push(sent);
      start = i + 1;
    }
    let rest = s.slice(start);
    if (!final && rest.length > 180) {
      const cut = rest.lastIndexOf(" ", 180);
      if (cut > 60) { out.push(rest.slice(0, cut).trim()); rest = rest.slice(cut); }
    }
    if (final && rest.trim()) { out.push(rest.trim()); rest = ""; }
    return { sentences: out, rest: rest };
  }

 // Incremental "reply" field from streamed Local LLM JSON tokens, so
 // complete sentences can be spoken before generation/action ends.
  function extractReplySoFar(raw) {
    const s = String(raw || "");
    const i = s.indexOf('"reply"');
    if (i === -1) return "";
    let j = s.indexOf(":", i + 7);
    if (j === -1) return "";
    j++;
    while (j < s.length && /\s/.test(s[j])) j++;
    if (s[j] !== '"') return "";
    j++;
    let out = "";
    for (; j < s.length; j++) {
      const c = s[j];
      if (c === '"') break;
      if (c === "\\") {
        const n = s[j + 1];
        if (n === undefined) break;
        if (n === "u") {
          const hex = s.slice(j + 2, j + 6);
          if (!/^[0-9a-fA-F]{4}$/.test(hex)) break;
          out += String.fromCharCode(parseInt(hex, 16));
          j += 5;
        } else {
          out += ({ n: "\n", t: "\t", r: "\r" })[n] || n;
          j++;
        }
      } else out += c;
    }
    return out;
  }

  function liveEnqueueSpeak(text) {
    const clean = String(text || "").trim().slice(0, 600);
    if (!clean || !state.liveVoice) return;
    const key = clean.toLowerCase().replace(/[.,!?;:।…\s]+/g, " ").trim();
 if (liveQueuedSentences.has(key)) return; // never speak a sentence twice
    if (liveQueuedSentences.size > 64) liveQueuedSentences.clear();
    liveQueuedSentences.add(key);
    liveBoundedPush(liveSpeakQueue, clean, LIVE_SPEAK_QUEUE_CAP);
    pumpLiveSpeak();
  }
  async function pumpLiveSpeak() {
    if (liveSpeaking) return;
    liveSpeaking = true;
    const gen = liveSpeakGen;
    try {
      while (state.liveVoice && gen === liveSpeakGen && liveSpeakQueue.length) {
        const sent = liveSpeakQueue.shift();
        liveSetPhase("speaking");
        liveMic.speakStartedAt = Date.now();
        setStatus("status_live_speaking", "speaking");
        renderLiveVoice();
 await speak(sent); // mic stays open: barge-in can cut this off
      }
 } finally { // a throw must never wedge the queue/drain waiters
      liveSpeaking = false;
      const waiters = liveDrainWaiters; liveDrainWaiters = [];
      waiters.forEach((resolve) => resolve());
    }
  }
  function liveSpeakDrain() {
    if (!liveSpeaking && !liveSpeakQueue.length) return Promise.resolve();
    if (liveDrainWaiters.length >= 8) liveDrainWaiters.shift()();
    return new Promise((resolve) => liveDrainWaiters.push(resolve));
  }
  function stopLiveSpeech() {
    liveSpeakGen++; liveSpeakQueue = [];
    if (speakAudio) { try { speakAudio.pause(); } catch (e) {} speakAudio = null; }
    if (speakFinish) speakFinish();
    api("/api/voice/stop", "POST", {}).catch(() => {});
  }

  function liveResetUtterance(keepPreRoll) {
    liveMic.chunks = keepPreRoll ? liveMic.preRoll.slice() : [];
    liveMic.speechSeen = false;
    liveMic.partialText = "";
    liveMic.speechTicks = 0;
    liveMic.bargeTicks = 0;
    liveMic.maxRms = 0;
    liveMic.startedAt = Date.now();
    liveMic.lastSpeechAt = Date.now();
  }

  function liveEnterListening() {
    if (!state.liveVoice) return;
    if (livePendingMuseSpeak && !state.busy) {
      const text = livePendingMuseSpeak; livePendingMuseSpeak = "";
      liveQueuedSentences = new Set();
      splitSentences(text, true).sentences.forEach((x) => liveEnqueueSpeak(x));
      liveSpeakDrain().then(() => {
        if (state.liveVoice && !state.busy) liveEnterListening();
      });
      return;
    }
    if (liveSpeaking || liveSpeakQueue.length) {
      liveSetPhase("speaking");
      liveSpeakDrain().then(() => {
        if (state.liveVoice && !state.busy && state.livePhase !== "waiting") {
          liveEnterListening();
        }
      });
      return;
    }
    liveResetUtterance(false);
    liveSetPhase("listening");
    state.voicePaused = false;
    setInterim(t("listening_live"));
    setStatus("status_live_listening", "listening");
    renderLiveVoice(); renderVoiceState(); renderStatus();
    scheduleLivePartial(liveMic.gen, true);
  }

  function onLiveVoiceButton() {
    if (state.liveVoice) stopLiveVoice(true);
    else startLiveVoice();
  }

  async function startLiveVoice() {
    if (state.liveVoice && liveMic.stream) return;
    hideError();
    await ensureResumed();
 enterVoicePill(); // big -> compact listening pill
 suspendWakeForVoice(); // Live call owns the mic; wake resumes after
    if (state.recording && !state.liveVoice) pauseVoice();
    if (state.muted) setMuted(false);
    if (!liveMic.stream && state.livePhase === "off") {
      liveSessionId++; liveEpoch++; liveCandidateEpoch = -1;
    }
    state.liveVoice = true;
    state.voiceSession = true;
    state.voicePaused = false;
    liveSetPhase("listening");
    renderLiveVoice(); renderStatus();
    if (!(await ensureVoiceReady())) {
 state.pendingLiveStart = true; // one-time setup, then auto-start
      renderLiveVoice();
      return;
    }
 if (!state.liveVoice) return; // tapped off during setup
    await liveOpenMic();
  }

  async function liveOpenMic() {
    const gen = ++liveMic.gen;
    let stream;
    try {
      if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
        throw Object.assign(new Error("no mic api"), { name: "NotFoundError" });
      }
      try { window.webkit && window.webkit.messageHandlers.orbital.postMessage("voice-session-start"); } catch (e) {}
      stream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }
      });
    } catch (e) {
 if (gen !== liveMic.gen || !state.liveVoice) return; // tapped off meanwhile
      state.liveVoice = false; liveForceOff();
      state.voiceSession = false; state.recording = false;
      renderLiveVoice(); renderStatus();
      showError(micDiagKey(e && e.name, 0, false), startLiveVoice);
      setStatus("status_error", "idle");
      return;
    }
    if (gen !== liveMic.gen || !state.liveVoice) {
      stream.getTracks().forEach((tr) => tr.stop());
      return;
    }
    const Ctx = window.AudioContext || window.webkitAudioContext;
 if (!Ctx) { // no WebAudio: never leak a live mic stream
      stream.getTracks().forEach((tr) => tr.stop());
      state.liveVoice = false; liveForceOff();
      state.voiceSession = false; state.recording = false;
      renderLiveVoice(); renderStatus();
      showError("mic_no_device", startLiveVoice);
      setStatus("status_error", "idle");
      return;
    }
    const ctx = new Ctx();
    if (ctx.resume) ctx.resume().catch(() => {});
    liveMic.stream = stream;
    liveMic.ctx = ctx;
    liveMic.sampleRate = ctx.sampleRate;
    liveMic.preRoll = []; liveMic.preRollSamples = 0;
    liveMic.noiseSamples = []; liveMic.noiseFloor = 0;
    liveMic.diagShown = false;
    liveMic.source = ctx.createMediaStreamSource(stream);
    liveMic.analyser = ctx.createAnalyser();
    liveMic.analyser.fftSize = 256;
    liveMic.processor = ctx.createScriptProcessor(2048, 1, 1);
    liveMic.processor.onaudioprocess = (ev) => {
      if (state.muted || !state.liveVoice) return;
      const chunk = new Float32Array(ev.inputBuffer.getChannelData(0));
      liveMic.preRoll.push(chunk);
      liveMic.preRollSamples += chunk.length;
      const cap = Math.floor(liveMic.sampleRate * LIVE_PREROLL_MS / 1000);
      while (liveMic.preRollSamples > cap && liveMic.preRoll.length > 1) {
        liveMic.preRollSamples -= liveMic.preRoll.shift().length;
      }
      if (state.livePhase === "listening") {
        liveMic.chunks.push(chunk);
 // Idle silence is not kept; speech is capped by endpointing.
 liveTrimChunks(liveMic.speechSeen ? 20 : 1.5); // RAM cap
      }
    };
    liveMic.source.connect(liveMic.analyser);
    liveMic.source.connect(liveMic.processor);
    liveMic.processor.connect(ctx.destination);
 state.recording = true; // waveform/mute/Stop stay visible in call
    api("/api/voice/live", "POST", { on: true }).catch(() => {});
    if (liveMic.levelTimer) clearInterval(liveMic.levelTimer);
    liveMic.levelTimer = setInterval(liveLevelTick, 120);
    liveEnterListening();
    showToast(t("live_voice_on"));
  }

  function liveTrimChunks(maxSec) {
    const cap = Math.floor(liveMic.sampleRate * maxSec);
    let total = 0;
    liveMic.chunks.forEach((c) => { total += c.length; });
    while (total > cap && liveMic.chunks.length > 1) {
      total -= liveMic.chunks.shift().length;
    }
  }

  function liveTeardownMic() {
    liveMic.gen++;
    if (liveMic.levelTimer) clearInterval(liveMic.levelTimer);
    if (liveMic.partialTimer) clearTimeout(liveMic.partialTimer);
    liveMic.levelTimer = null; liveMic.partialTimer = null;
    if (liveMic.partialAbort) {
      try { liveMic.partialAbort.abort(); } catch (e) {}
      liveMic.partialAbort = null;
    }
    try {
      if (liveMic.processor) liveMic.processor.disconnect();
      if (liveMic.source) liveMic.source.disconnect();
      if (liveMic.stream) liveMic.stream.getTracks().forEach((tr) => tr.stop());
      if (liveMic.ctx) liveMic.ctx.close().catch(() => {});
    } catch (e) { /* already closed */ }
    liveMic.stream = null; liveMic.ctx = null;
    liveMic.chunks = []; liveMic.preRoll = []; liveMic.preRollSamples = 0;
    if (orb) orb.setAudioLevel(0);
    setWaveformLevel(0, true); setMicMeter(0, false);
  }

  function stopLiveVoice(announce, silent) {
    if (!state.liveVoice && !liveMic.stream) { liveForceOff(); return; }
    state.liveVoice = false;
    liveForceOff();
    state.pendingLiveStart = false;
    state.voiceSession = false;
    state.recording = false;
    liveWaitingMuseId = ""; livePendingMuseSpeak = "";
    stopLiveSpeech();
    liveTeardownMic();
    if (!silent) api("/api/voice/live", "POST", { on: false }).catch(() => {});
    renderLiveVoice(); renderVoiceState(); renderStatus();
 exitVoicePill(); // restore big/pill where the call started
    if (announce) {
      setInterim("");
      setStatus("status_ready", "idle");
      showToast(t("live_voice_off"));
 setTimeout(startWakeIfEnabled, 800); // wake resumes after call
    }
  }

  function liveLevelTick() {
    if (!state.liveVoice || !liveMic.analyser) return;
    if (!liveMic.levelBuf ||
        liveMic.levelBuf.length !== liveMic.analyser.frequencyBinCount) {
      liveMic.levelBuf = new Uint8Array(liveMic.analyser.frequencyBinCount);
    }
 const buf = liveMic.levelBuf; // reused: no 14/s allocation in a call
    liveMic.analyser.getByteTimeDomainData(buf);
    let peak = 0, sum = 0;
    for (let i = 0; i < buf.length; i++) {
      const v = (buf[i] - 128) / 128;
      peak = Math.max(peak, Math.abs(v));
      sum += v * v;
    }
    const rms = Math.sqrt(sum / buf.length);
    if (orb) orb.setAudioLevel(state.muted ? 0 : peak);
    setWaveformLevel(state.muted ? 0 : Math.min(1, Math.sqrt(rms) * 2.2 + peak * 0.5));
    if (state.muted) { setMicMeter(0, false); return; }
    const now = Date.now();
    if (liveMic.noiseSamples.length < 8) {
      liveMic.noiseSamples.push(rms);
      liveMic.noiseFloor = Math.min(0.01, Math.min.apply(null, liveMic.noiseSamples));
    }
    liveMic.maxRms = Math.max(liveMic.maxRms, rms);
    const thr = speechThreshold(liveMic.noiseFloor);
    const isSpeech = rms > thr.rms || peak > thr.peak;
    setMicMeter(rms, isSpeech);
    if (state.livePhase === "listening") {
      if (isSpeech) {
        liveMic.speechTicks++;
        if (liveMic.speechTicks >= 2) liveMic.speechSeen = true;
        liveMic.lastSpeechAt = now;
      } else liveMic.speechTicks = 0;
      if (liveMic.speechSeen && now - liveMic.lastSpeechAt >= LIVE_SILENCE_MS) {
 liveFinishUtterance(); // natural pause ends the utterance
      } else if (liveMic.speechSeen && now - liveMic.startedAt > 30000) {
 liveFinishUtterance(); // 30s utterance cap
      } else if (!liveMic.speechSeen && now - liveMic.startedAt > 30000) {
 // Continuous call: silence never ends it. Diagnose once, keep
 // listening (wrong/muted mic must not look like a dead call).
        if (!liveMic.diagShown) {
          liveMic.diagShown = true;
          if (!liveMic.partialText) {
            setInterim(t(micDiagKey("", liveMic.maxRms, false)));
          }
        }
        const diag = liveMic.diagShown;
        liveResetUtterance(false);
        liveMic.diagShown = diag;
      }
      return;
    }
 // Thinking / speaking / waiting: barge-in monitor. Higher bar
 // while Orbital itself is talking (speaker echo), sustained
 // speech only, short grace after each sentence starts. Approval
 // cards are exempt: Allow/Deny stays a deliberate tap.
    if (approvalShowingId) { liveMic.bargeTicks = 0; return; }
    const talking = state.livePhase === "speaking" || speaking;
    if (talking && now - liveMic.speakStartedAt < 300) return;
    if (!talking && now - liveMic.thinkingAt < 400) return;
    const bargeRms = talking ? Math.max(thr.rms * 2.4, 0.02)
                             : Math.max(thr.rms * 1.4, 0.01);
    const bargePeak = talking ? Math.max(thr.peak * 1.9, 0.13)
                              : Math.max(thr.peak * 1.3, 0.06);
    if (rms > bargeRms || peak > bargePeak) {
      liveMic.bargeTicks++;
 if (liveMic.bargeTicks >= 3) liveBargeIn(); // ~210ms sustained
    } else liveMic.bargeTicks = 0;
  }

  function liveBargeIn() {
    if (!state.liveVoice || state.livePhase === "listening") return;
    if (liveWaitingMuseId) {
      if (liveSupersededMuse.size >= 20) {
        liveSupersededMuse.delete(liveSupersededMuse.values().next().value);
      }
 liveSupersededMuse.add(liveWaitingMuseId); // shown, not spoken
      liveWaitingMuseId = "";
    }
 stopLiveSpeech(); // TTS queue flushed, speech cuts immediately
 liveEpoch++; liveCandidateEpoch = -1; // in-flight candidate is stale
    if (liveMic.partialAbort) {
      try { liveMic.partialAbort.abort(); } catch (e) {}
      liveMic.partialAbort = null;
    }
    const wasBusy = state.busy;
 liveResetUtterance(true); // pre-roll keeps the first words
    liveMic.speechSeen = true;
    liveMic.startedAt = Date.now() - 600;
    liveMic.lastSpeechAt = Date.now();
    liveSetPhase("listening");
    setInterim(t("listening_live"));
    setStatus("status_live_listening", "listening");
    renderStatus();
    scheduleLivePartial(liveMic.gen, true);
 if (wasBusy) interruptCurrent(); // abort generation/provider turn
  }

  function scheduleLivePartial(gen, first) {
    if (liveMic.partialTimer) clearTimeout(liveMic.partialTimer);
    liveMic.partialTimer = setTimeout(() => {
      if (gen !== liveMic.gen || !state.liveVoice ||
          state.livePhase !== "listening") return;
      liveSendPartial(gen);
      scheduleLivePartial(gen, false);
 }, first ? 1000 : 2800); // partial whisper: half as often (RAM/CPU)
  }
  async function liveSendPartial(gen) {
    const sid = liveSessionId, epoch = liveEpoch;
    if (liveMic.partialInflight || state.muted || !liveMic.speechSeen ||
        gen !== liveMic.gen || state.livePhase !== "listening") return;
    const want = Math.floor(liveMic.sampleRate * PARTIAL_WINDOW_MS / 1000);
    let total = 0;
    liveMic.chunks.forEach((c) => { total += c.length; });
    let skip = Math.max(0, total - want);
    const windowChunks = [];
    for (const c of liveMic.chunks) {
      if (skip >= c.length) { skip -= c.length; continue; }
      windowChunks.push(skip ? c.subarray(skip) : c);
      skip = 0;
    }
    if (!windowChunks.length) return;
    liveMic.partialInflight = true;
    try {
      const wav = encodeWav16k(windowChunks, liveMic.sampleRate);
      const ctl = typeof AbortController !== "undefined" ? new AbortController() : null;
      liveMic.partialAbort = ctl;
      const deadline = setTimeout(() => { if (ctl) try { ctl.abort(); } catch (e) {} }, 12000);
      const data = await api("/api/voice/transcribe", "POST", {
        audioBase64: bytesToBase64(wav),
        lang: state.voiceLang || "auto",
        partial: true
      }, ctl ? ctl.signal : undefined).finally(() => clearTimeout(deadline));
      if (gen !== liveMic.gen || !liveIsCurrent(sid, epoch) ||
          state.livePhase !== "listening") return;
      const text = String((data && data.text) || "").trim();
      if (text) {
        liveMic.partialText = mergeTranscript(liveMic.partialText, text);
 setInterim(liveMic.partialText); // live words, while speaking
      }
    } catch (e) { /* partials are best-effort; final still runs */ }
    finally { liveMic.partialInflight = false; }
  }

  async function liveFinishUtterance() {
    if (!state.liveVoice || state.livePhase !== "listening" ||
        !liveMic.speechSeen) return;
 // VAD endpoint -> exactly one candidate utterance per epoch;
 // a second endpoint/barge can never dispatch it twice.
    const sid = liveSessionId, epoch = ++liveEpoch;
    if (liveCandidateEpoch === epoch) return;
    liveCandidateEpoch = epoch;
    liveSetPhase("thinking", sid, epoch);
    liveMic.thinkingAt = Date.now();
    if (liveMic.partialTimer) clearTimeout(liveMic.partialTimer);
    if (liveMic.partialAbort) {
      try { liveMic.partialAbort.abort(); } catch (e) {}
      liveMic.partialAbort = null;
    }
    const chunks = liveMic.chunks;
    const partialText = liveMic.partialText;
    const maxRms = liveMic.maxRms;
    liveMic.chunks = [];
    renderLiveVoice();
    const wav = encodeWav16k(chunks, liveMic.sampleRate);
    if (wav.length <= 44 + 3200 && !partialText) { liveEnterListening(); return; }
    setStatus("status_transcribing", "thinking");
    const gen = liveMic.gen;
    try {
      const data = await api("/api/voice/transcribe", "POST", {
        audioBase64: bytesToBase64(wav),
        lang: state.voiceLang || "auto"
      });
      if (gen !== liveMic.gen || !liveIsCurrent(sid, epoch)) return;
      if (state.livePhase !== "thinking") return; // barged in meanwhile
      let text = String((data && data.text) || "").trim();
      if (!text) text = String(partialText || "").trim();
      if (!text) {
        showToast(t(micDiagKey("", maxRms, true)));
 liveEnterListening(); // call continues, say it again
        return;
      }
      if (isWakeStop(text)) { await onStop(); return; }
      if (isEchoTranscript(text)) {
        showToast(t("echo_ignored"));
        liveEnterListening();
        return;
      }
      setInterim(t("heard_prefix") + "\u201c" + text + "\u201d");
 // Exact instruction to the selected brain only; reply spoken,
 // then sendChat returns the call to listening/waiting.
      await sendChat(text, { fromVoice: true, live: true });
    } catch (e) {
      if (!liveIsCurrent(sid, epoch) || gen !== liveMic.gen) return;
      const d = (e && e.data) || {};
      if (d.code === "engine_missing" || d.code === "model_missing" ||
          d.code === "model_corrupt") {
        stopLiveVoice(false);
        state.voiceReady = false; renderVoiceState();
        showError("error_voice", startLiveVoice);
        setStatus("status_error", "idle");
        return;
      }
      showToast(d.message ? scrub(d.message) : t("error_voice"));
      liveEnterListening();
    }
  }

 // ---------- connect Muse ----------

  let connectRenderSig = "";
  function renderConnectState() {
    const s = state.connectState;
    const sig = [s, state.lang, state.connectStageEn, state.connectStageBn,
      state.museConnected ? 1 : 0, state.connectHint ? 1 : 0, state.musePaired ? 1 : 0].join("|");
    if (sig === connectRenderSig) return;
    connectRenderSig = sig;
 // Stage persists with error+Retry; never disappears silently.
    $("connectState").textContent = state.museConnected ? t("state_ready")
      : s === "connecting" ? t("connect_connecting") : "";
    $("btnConnect").classList.toggle("active", s === "ready" || s === "connecting");
    $("btnConnectCopy").disabled = s !== "ready";
    $("btnConnectDisconnect").disabled = !(s === "ready" || s === "connecting");
    const brainDisc = $("btnBrainDisconnect");
    if (brainDisc) brainDisc.disabled = !(s === "ready" || s === "connecting");
    const strip = $("connectStrip");
 // once Muse really connected (verified + call under
 // this token generation) the Copy/Diagnostics strip hides;
 // Disconnect stays reachable in the Brain panel.
    const showStrip = (s === "ready" && !state.museConnected && !state.musePaired) ||
      s === "connecting" || s === "failed" || (state.connectHint && !state.musePaired);
    if (strip) strip.classList.toggle("hidden", !showStrip);
    $("btnConnect").classList.toggle("ready", s === "ready");
    $("connectMessage").textContent = (state.connectHint && s !== "ready" && s !== "connecting" ? t("brain_muse_prompt") : "") ||
      (state.lang === "bn" ? state.connectStageBn : state.connectStageEn) ||
      (s === "ready" ? t("connect_ready")
      : s === "connecting" ? t("connect_connecting")
      : s === "failed" ? t("connect_failed")
      : t("connect_idle"));
  }
  function applyConnectStatus(data) {
    const c = unwrapConnect(data);
    const prevConnectState = state.connectState;
    const prevMuseConnected = state.museConnected;
    if (c && typeof c.paired === "boolean") state.musePaired = c.paired;
    if (c && typeof c.museConnected === "boolean") {
      state.museConnected = c.museConnected && c.state === "ready";
      if (state.museConnected) {
        state.connectHint = false;
        if (!state.busy && !state.stopped) setStatus("status_connected", "idle");
      } else if (state.statusKey === "status_connected" || state.statusKey === "status_waiting_muse") {
        setStatus(state.musePaired ? "status_waiting_muse" : "status_not_connected", "idle");
      }
    }
    if (c && c.state && c.state !== state.connectState) {
      if (c.state === "ready" || c.state === "connecting") state.connectCopied = false;
      state.connectState = c.state;
    }
    if (c && c.state === "stopped") { state.connectStageEn = ""; state.connectStageBn = ""; }
    if (c && (c.stageBn || c.messageBn)) state.connectStageBn = c.stageBn || c.messageBn;
    if (c && (c.stage || c.message)) state.connectStageEn = c.stage || c.message;
    if (c && c.state === "failed") {
      const suffix = c.errorCode ? " (" + c.errorCode + ")" : "";
      state.connectStageBn = (c.stageBn || c.messageBn || "") + suffix;
      state.connectStageEn = (c.stage || c.message || "") + suffix;
 // never force-expand on background failure (strip in panel)
    }
    renderConnectState();
 // Brain dropdown label must follow the bridge (uiSync poll):
 // without this it stayed "not connected" after auto-reconnect
 // reached Ready, until some unrelated manual refresh.
    if (state.connectState !== prevConnectState ||
        state.museConnected !== prevMuseConnected) refreshBrainSelector();
    return c;
  }
  function stopConnectPolling() {
    if (connectPollTimer) clearInterval(connectPollTimer);
    connectPollTimer = null;
  }
  const CONNECT_TERMINAL = ["failed", "stopped", "needs_download"];
  let connectPollTick = 0;
  function pollConnect() {
    stopConnectPolling();
    connectPollTick = 0;
    connectPollTimer = setInterval(async () => {
      if (connectInflight || document.hidden) return;
 // Ready is not terminal until Muse actually calls:
 // fast while connecting, slow (~5s) while Ready-but-waiting,
 // stop once connected (strip hides, uiSync keeps truth).
      if (state.connectState === "ready") {
        if (state.museConnected) { stopConnectPolling(); return; }
        connectPollTick++;
        if (connectPollTick % 7 !== 0) return;
      }
      connectInflight = true;
      try {
        const c = applyConnectStatus(await api("/api/connect/status", "GET", null, timeoutSignal(4000)));
        connectPollFails = 0;
        if (state.connectState === "ready") {
          refreshBrainSelector();
          setStatus(state.museConnected ? "status_connected" : state.musePaired ? "status_waiting_muse" : "status_not_connected", "idle");
          if (state.museConnected) stopConnectPolling();
 // else: slow poll continues until Muse calls
        } else if (CONNECT_TERMINAL.indexOf(state.connectState) !== -1) {
          stopConnectPolling();
          if (state.connectState === "needs_download") {
            await connectConsentFlow(c.sizeMb);
          } else if (state.connectState === "failed") {
            setStatus("status_error", "idle");
            showError("connect_retry", onConnectButton); // plain Bangla + retry, never silent
          } else {
            setStatus("status_ready", "idle");
          }
        }
      } catch (e) {
 // Transient poll error != failed: keep polling.
        connectPollFails++;
        if (connectPollFails >= 5) {
          stopConnectPolling();
          state.connectState = "failed";
          renderConnectState();
          showError("connect_retry", onConnectButton);
        }
      } finally { connectInflight = false; }
 }, 700); // live connect stage
  }
  function askConnectConsent(sizeMb) {
 if (connectConsentResolver) return Promise.resolve(false); // single-flight
    return new Promise((resolve) => {
      connectConsentResolver = resolve;
      $("connectConsentText").textContent =
        t("connect_setup_text", { size: Math.round(Number(sizeMb) || 53) });
      forceExpand();
      openDialog($("connectConsentDialog"));
    });
  }
  async function connectConsentFlow(sizeMb) {
    try { return await connectConsentFlowInner(sizeMb); }
    catch (e) { state.connectState = "failed"; renderConnectState(); showError("connect_retry", onConnectButton); }
  }
  async function connectConsentFlowInner(sizeMb) {
    const ok = await askConnectConsent(sizeMb);
    if (!ok) {
      state.connectState = "stopped";
      renderConnectState();
      setStatus("status_ready", "idle");
      return;
    }
    await startConnect(true);
  }
  let startConnectInflight = false;
  async function startConnect(consent) {
 if (startConnectInflight) return; // no double start
    startConnectInflight = true;
    try { await startConnectInner(consent); } finally { startConnectInflight = false; }
  }
  async function startConnectInner(consent) {
 // Click feedback immediately: Connecting before any network wait.
    state.connectState = "connecting";
    renderConnectState();
    setStatus("status_connecting", "thinking");
    const data = await api("/api/connect/start", "POST", { consentDownload: !!consent });
    const c = applyConnectStatus(data);
    if (state.connectState === "needs_download") {
      await connectConsentFlow(c.sizeMb);
    } else if (state.connectState === "ready") {
      setStatus(state.museConnected ? "status_connected" : state.musePaired ? "status_waiting_muse" : "status_not_connected", "idle");
 pollConnect(); // slow-poll until Muse actually calls
    } else if (state.connectState === "failed") {
      setStatus("status_error", "idle");
      showError("connect_retry", onConnectButton);
    } else {
      state.connectState = "connecting";
      renderConnectState();
      pollConnect();
    }
  }
  async function onConnectButton() {
 surfaceConnectStrip(); // strip lives in expanded/big, not Ask
    await ensureResumed();
    if (state.connectState === "ready") { pollConnect(); return; }
    if (state.connectState === "connecting") { pollConnect(); return; }
    try {
      await startConnect(false);
    } catch (e) {
      state.connectState = "failed";
      renderConnectState();
      showError("connect_retry", onConnectButton);
      setStatus("status_error", "idle");
    }
  }
  async function copyConnectDetails(prefix) {
    if (state.connectState !== "ready") return;
    try {
      const data = await api("/api/connect/copy", "POST", {});
      if (!data || !data.ok) {
        showToast(pickMsg(data) || t("connect_failed"));
        applyConnectStatus(await api("/api/connect/status", "GET").catch(() => null));
        return;
      }
      const text = data.copyText ? (prefix || "") + String(data.copyText) : "";
      if (!text) throw new Error("empty");
      let copied = false;
      if (navigator.clipboard && navigator.clipboard.writeText) {
        await navigator.clipboard.writeText(text).then(() => { copied = true; }).catch(() => {});
      }
      if (!copied) {
 // Off-screen fallback; the value is never shown on the page.
        const ta = document.createElement("textarea");
        ta.value = text;
        ta.style.position = "fixed";
        ta.style.opacity = "0";
        document.body.appendChild(ta);
        ta.select();
        copied = document.execCommand("copy");
        document.body.removeChild(ta);
      }
      state.connectCopied = copied; showToast(copied ? t("connect_copied") : t("error_generic")); return copied;
    } catch (e) {
      showToast(t("error_generic"));
    }
  }
  async function configureMuse() {
 // One flow: connect -> wait Ready -> copy bridge (with the
 // Orbital Connection side-chat instruction) -> open Muse.
    const btn = $("btnMuseConfigure"); if (btn) btn.disabled = true;
    try {
      showToast(t("configure_wait"), true);
      if (state.connectState !== "ready") await onConnectButton();
      for (let i = 0; i < 60 && state.connectState !== "ready"; i++) {
        await new Promise((r) => setTimeout(r, 1000));
        applyConnectStatus(await api("/api/connect/status", "GET").catch(() => null));
      }
      if (state.connectState !== "ready") { showToast(t("connect_failed")); return; }
      const prefix = "Orbital Connection\n" +
        "This is my Orbital bridge connection. Keep this chat named " +
        "\"Orbital Connection\". Connect now, then answer my Orbital " +
        "commands from here.\n\n";
      const copied = await copyConnectDetails(prefix);
      if (!copied) return;
      await api("/api/control/open", "POST", { target: "https://muse.ai" }).catch(() => null);
      showToast(t("configure_paste"));
    } finally { if (btn) btn.disabled = false; }
  }
  async function disconnectConnect() {
    stopConnectPolling();
    const d = await api("/api/connect/disconnect", "POST", {}).catch(() => null);
    if (!d || !d.ok) {
      showToast(pickMsg(d) || t("error_generic"));
      applyConnectStatus(await api("/api/connect/status", "GET").catch(() => null));
      return;
    }
    applyConnectStatus(d);
    state.connectState = "stopped"; state.connectCopied = false;
    state.connectHint = false; state.museConnected = false; state.musePaired = false;
    connectRenderSig = ""; renderConnectState();
    refreshBrainSelector();
    setStatus("status_ready", "idle");
    showToast(t("connect_disconnected"));
  }

 // ---------- stop everything ----------

  async function onStop() {
 stopLiveVoice(false); // Stop ends the Live call (mic + speech off)
    voiceGen++; speakGen++; transcribeGen++;
    state.stopped = true;
 stopWake(); // Stop = wake mic fully off, in-flight wake invalidated
    renderStopToggle();
    if (state.mode === "orb") setMode("pill");
    state.voiceSession = false;
    state.voicePaused = true;
    state.pendingVoiceStart = false;
    stopVoicePolling();
 // Pause does not disconnect Muse: keep connect state/polling.
    connectRenderSig = ""; renderConnectState();
    cancelRecording();
    renderVoiceState();
    if (state.live) { setLiveStream(false); state.live = false; renderLiveState(); }
    chatGen++;
    if (chatAbort) { try { chatAbort.abort(); } catch (e) {} chatAbort = null; }
    if (speakAudio) { try { speakAudio.pause(); } catch (e) {} speakAudio = null; }
    if (speakFinish) speakFinish();
    clearApprovalQueue();
    state.busy = false;
    await api("/api/stop", "POST", {}).catch(() => {});
    setInterim("");
    setStatus("status_stopped", "paused");
    showToast(t("stopped_toast"));
  }

 // ---------- updates (Updates panel, separate from Settings) ----------

 // Thin live progress bar: real download bytes/% first,
 // then install milestone %. Minimal 3px bar + small label.
  function fmtMB(bytes) {
    if (!bytes || bytes <= 0) return "";
    return (bytes / 1048576).toFixed(1) + " MB";
  }
  function renderThinProgress(prefix, st) {
    const wrap = $(prefix + "Progress"); if (!wrap) return;
    const phase = st && st.phase;
    if (!phase || phase === "idle") { wrap.classList.add("hidden"); return; }
    wrap.classList.remove("hidden");
    const dl = Math.max(0, Math.min(100, Number(st.downloadPercent) || 0));
    const ins = Math.max(0, Math.min(100, Number(st.installPercent) || 0));
    let pct = 0, key = "progress_checking";
    if (phase === "downloading") { pct = dl; key = "progress_downloading"; }
    else if (phase === "verifying") { pct = ins; key = "progress_verifying"; }
    else if (phase === "installing") { pct = ins; key = "progress_installing"; }
    else if (phase === "restarting") { pct = ins; key = "progress_restarting"; }
    else if (phase === "done") { pct = 100; key = "progress_done"; }
    else if (phase === "failed" || phase === "error") { pct = dl || ins; key = "progress_downloading"; }
    $(prefix + "ProgressBar").style.width = pct + "%";
    $(prefix + "ProgressTrack").setAttribute("aria-valuenow", String(pct));
    let label = t(key, { pct: pct });
    if (phase === "downloading" && st.totalBytes > 0) {
      label += " · " + fmtMB(st.downloadedBytes) + " / " + fmtMB(st.totalBytes);
    }
    $(prefix + "ProgressLabel").textContent = label;
  }
  let updateMessageRender = null;
  function setUpdateMessage(render) {
    updateMessageRender = typeof render === "function" ? render
      : () => String(render || "");
    renderUpdateMessage();
  }
  function renderUpdateMessage() {
    const el = $("updateMessage");
    if (el) el.textContent = updateMessageRender
      ? updateMessageRender() : t("update_idle");
  }
  async function checkUpdate() {
    setUpdateMessage(() => t("update_checking"));
    $("updateNotes").classList.add("hidden");
    $("btnApplyUpdate").classList.add("hidden");
    try {
      const data = await api("/api/update/check", "POST", {});
      if (data && data.available) {
        setUpdateMessage(() => t("update_available",
          { version: scrub(data.latestVersion || data.version) || "" }) +
          (data.assetSize ? t("update_size", { size: Math.round(data.assetSize / 1048576) }) : ""));
        $("btnLaterUpdate").classList.remove("hidden");
        const notes = scrub(data.releaseNotes || data.notes);
        if (notes) {
          $("updateNotes").textContent = notes;
          $("updateNotes").classList.remove("hidden");
        }
        $("btnApplyUpdate").classList.remove("hidden");
      } else if (data && data.state === "up_to_date") {
        const cur = scrub(data.currentVersion), lat = scrub(data.latestVersion || data.version);
        setUpdateMessage(() => t("update_none") +
          (cur ? " (v" + cur + (lat ? " / " + t("update_latest_word") + " v" + lat : "") + ")" : ""));
      } else if (data && (data.error || data.state === "error" || data.state === "not_configured" || data.stopped || !data.state)) {
 // Check failed: say so in Bangla, never "already newest".
        setUpdateMessage(() => pickMsg(data) || t("update_failed"));
      } else if (data && data.state === "checking") {
        setUpdateMessage(() => t("update_checking"));
      } else {
        setUpdateMessage(() => t("update_failed")); // unknown != newest
      }
    } catch (e) {
      setUpdateMessage(() => t("update_failed"));
    }
  }
  let updatePoll = null;
  function pollUpdateProgress() {
    if (updatePoll) return;
    updatePoll = setInterval(async () => {
      try {
        const p = await api("/api/update/status", "POST", {});
 if (document.hidden) return; // hidden poll guard
        if (p && p.phase && p.phase !== "idle") {
          renderThinProgress("update", p);
          setUpdateMessage(() => pickMsg(p) || t("update_applying"));
          $("btnCancelUpdate").classList.toggle("hidden",
            !(p.phase === "downloading" || p.phase === "checking"));
          if (p.phase === "done" || p.phase === "failed") {
            clearInterval(updatePoll); updatePoll = null;
            $("btnCancelUpdate").classList.add("hidden");
          }
        }
      } catch (e) { /* restarting: keep polling briefly */ }
    }, 600);
    setTimeout(() => { if (updatePoll) { clearInterval(updatePoll); updatePoll = null; } }, 180000);
  }
  async function applyUpdate() {
    $("btnApplyUpdate").disabled = true;
    try {
      const data = await api("/api/update/apply", "POST", {});
      if (data && data.needsApproval && data.approvalId) {
        setUpdateMessage(() => scrub(state.lang === "bn" ? (data.descriptionBn || data.description) : data.description) || t("update_applying"));
 queueApproval(data); // version+hash shown on approval card
        pollUpdateProgress();
      } else {
        setUpdateMessage(() => pickMsg(data) || t("update_none"));
      }
    } catch (e) {
      setUpdateMessage(() => t("update_failed"));
    } finally {
      $("btnApplyUpdate").disabled = false;
    }
  }
 // ---------- v5.8 manual brain selector ----------
  function brainDisplayName(o, short) {
    if (!o) return "";
    if (o.id === "orbital") return short ? t("brain_short_orbital") : t("brain_orbital");
    if (o.id === "muse") return short ? t("brain_short_muse") : t("brain_muse");
    if (o.id === "llm") return short ? t("brain_short_llm") : t("brain_llm");
    const key = "brain_name_" + String(o.id || "").replace(/-/g, "_");
    const friendly = t(key);
    if (friendly && friendly !== key) return friendly;
    return t("brain_name_other");
  }
  const UNRESTRICTED_MODELS = ["cognitivecomputations/dolphin-mistral-24b-venice-edition", "thedrummer/cydonia-24b-v4.1"];
  function isUnrestrictedModel(m) { return UNRESTRICTED_MODELS.indexOf(String(m || "")) !== -1; }
  function modelBadge(m, info) {
    if ((info && info.note === "uncensored") || isUnrestrictedModel(m)) return "\uD83D\uDD13 " + t("model_unrestricted");
    if (info && info.free) return "\uD83C\uDD93 " + t("model_free");
    if (info && info.note === "paid") return t("model_paid");
    return "";
  }
  function prettyModel(m) {
    return String(m || "").split("/").pop().replace(/[-_]+/g, " ").trim();
  }
  function brainOptionLabel(o) {
    if (o && o.id === "muse") return t("brain_muse");
    let label = brainDisplayName(o, false);
    if (o.model && o.id !== "orbital" && o.id !== "muse") label += " · " + prettyModel(o.model);
    if (isUnrestrictedModel(o.model)) label += " · \uD83D\uDD13 " + t("model_unrestricted");
 // : map backend status, never blanket
 // "not connected" for a ready/waiting bridge.
    if (!o.connected) {
      const st = o.status || "not_connected";
      if (st === "ready" || st === "waiting") label += " — " + t("brain_ready");
      else if (st === "connecting") label += " — " + t("brain_connecting");
      else label += " — " + t("brain_not_connected");
    }
    return label;
  }
  let brainSelectorSig = "";
  function renderBrainSelector() {
    const sel = $("brainSelect");
    if (!sel) return;
    const data = state.brainSelector;
    const options = (data && data.options) || [];
    const selection = (data && data.selection) || "orbital";
 // ui/state poll must not rebuild the dropdown every few
 // seconds (it closed/reset the user's open selection). Rebuild
 // only when something actually changed, never while focused.
    const sig = selection + "|" + state.lang + "|" + options.map((o) =>
      o.id + ":" + (o.connected ? 1 : 0) + ":" + (o.selectable ? 1 : 0) +
      ":" + (o.status || "") + ":" + (o.model || "")).join(",");
 // badge/hint ALWAYS update (header must show the actual
 // selected brain). Only rebuilding the option list is skipped
 // while focused — the old early return left "Muse" in the
 // header after selecting OpenRouter.
    const rebuild = sig !== brainSelectorSig &&
      !(document.activeElement === sel && brainSelectorSig !== "" && sel.options.length);
    if (rebuild) {
      brainSelectorSig = sig;
      while (sel.firstChild) sel.removeChild(sel.firstChild);
      options.forEach((o) => {
        const opt = document.createElement("option");
        opt.value = o.id;
        opt.textContent = brainOptionLabel(o);
        opt.disabled = !o.selectable;
        opt.selected = o.id === selection;
        sel.appendChild(opt);
      });
    }
 // : always the backend selection, so a failed
 // select visibly reverts instead of pretending it worked.
    if (document.activeElement !== sel || rebuild) sel.value = selection;
    const active = options.find((o) => o.id === selection);
    const badge = $("brainBadge");
    if (badge) {
 // pill badge is SHORT only (e.g. "Muse") so it can never
 // overlap the mic/keyboard/X icons; full label stays in title+panel.
      badge.textContent = active ? brainDisplayName(active, true) + (isUnrestrictedModel(active.model) ? " \uD83D\uDD13" : "") : "";
      badge.title = active ? t("brain_active_label", { n: brainOptionLabel(active) }) : "";
    }
 // Minimal composer: Connect only for Muse brain (or live connect).
    const bc = $("btnConnect");
    if (bc) bc.classList.toggle("hidden", !(selection === "muse" || state.connectState === "ready" || state.connectState === "connecting"));
  }
  let brainSelectorInflight = false;
  async function refreshBrainSelector() {
 if (brainSelectorInflight) return; // coalesce uiSync + pollConnect
    brainSelectorInflight = true;
    const d = await api("/api/brain/selector", "GET", null, timeoutSignal(4000)).catch(() => null);
    brainSelectorInflight = false;
    if (d && d.brainSelector) {
      state.brainSelector = d.brainSelector;
      if (d.providers) state.aiProviders = d.providers;
      renderBrainSelector();
      renderAIProviders();
    }
  }
 // Provider select attempt: save (when payload given) -> real
 // test -> select only if the test passes. Failure reverts.
  async function providerSaveTestSelect(providerId, payload) {
    await ensureResumed();
    if (payload) {
      const sv = await api("/api/ai/save", "POST", payload).catch(() => ({}));
      if (sv && sv.providers) { state.aiProviders = sv.providers; }
      if (!sv || sv.ok === false) {
        if (sv && sv.error) showToast(pickError(sv.error));
        renderAIProviders(); refreshBrainSelector();
        return false;
      }
    }
    const td = await api("/api/ai/test", "POST", { provider: providerId }).catch(() => ({}));
    if (td && td.providers) { state.aiProviders = td.providers; }
    if (!td || !td.ok) {
      showToast(pickMsg(td) || t("brain_connect_first"));
 renderAIProviders(); refreshBrainSelector(); // revert to truth
      return false;
    }
    const d = await api("/api/brain/select", "POST", { brain: providerId }).catch(() => null);
    if (d && d.brainSelector) {
      state.brainSelector = d.brainSelector;
      if (d.providers) state.aiProviders = d.providers;
    }
    renderBrainSelector(); renderAIProviders();
    return !!(d && d.ok);
  }
  async function onBrainSelect(ev) {
    const brain = ev.target.value;
 await ensureResumed(); // selecting a brain is an explicit action
    const opt = ((state.brainSelector && state.brainSelector.options) || [])
      .find((o) => o.id === brain);
 // Provider with a saved credential but not Connected: attempt
 // a real test first; select only on success, revert on failure.
    if (opt && opt.kind === "provider" && !opt.connected && opt.selectable) {
      const ok = await providerSaveTestSelect(brain, null);
      if (!ok) {
        ev.target.value = (state.brainSelector && state.brainSelector.selection) || "orbital";
        openBrainPanel("aiBox");
        setSectionExpanded("ai", true);
      } else {
        showToast(t("brain_selected", { n: brainDisplayName(opt, true) }), true);
      }
      return;
    }
    const d = await api("/api/brain/select", "POST", { brain: brain }).catch(() => null);
    if (d && d.brainSelector) {
      state.brainSelector = d.brainSelector;
      if (d.providers) state.aiProviders = d.providers;
      renderBrainSelector();
      renderAIProviders();
      const active = (d.brainSelector.options || []).find((o) => o.id === d.brainSelector.selection);
      if (d.ok && active) showToast(t("brain_selected", { n: brainDisplayName(active, true) }), true);
      if (d.ok && brain === "muse") {
 // auto-connect: selecting Muse starts the bridge
 // itself (no extra Connect tap), unless already connected.
        state.connectHint = false;
        connectRenderSig = ""; renderConnectState();
        if (!state.museConnected && state.connectState !== "ready" &&
            state.connectState !== "connecting") {
          surfaceConnectStrip();
          try { await startConnect(false); }
          catch (e) {
            state.connectState = "failed";
            connectRenderSig = ""; renderConnectState();
            showError("connect_retry", onConnectButton);
          }
        } else if (state.connectState === "ready" && !state.museConnected) {
          surfaceConnectStrip();
          pollConnect();
        }
      }
      if (d.ok && brain === "llm" && active && !active.connected) {
        showToast(t("llm_status_none")); // guide to Brain > Local LLM
        openBrainSection("llm");
      }
      if (!d.ok) {
        showToast(t("brain_connect_first"));
        ev.target.value = d.brainSelector.selection;
        openBrainSection(brain === "llm" ? "llm" : "ai");
      }
    } else {
      showToast(t("error_generic"));
      refreshBrainSelector();
    }
    focusComposer();
  }

 // ---------- v7.8 collapsible sections (AI Connect / Local LLM) ----------
 // One-line header (title + live status + chevron); body animates
 // open/closed. Default collapsed; the user's choice persists in
 // localStorage across restart/update. Collapsed body is inert, so
 // no hidden button/input can be tapped, tabbed to, or steal focus
 // from Ask/mic. Status stays truthful in the header while collapsed
 // (provider in use / selected model + size + RAM / download %).
  const SECTION_DEFS = {
    ai: { box: "aiBox", toggle: "aiSectionToggle", body: "aiSectionBody",
      status: "aiSectionStatus", key: "orbital.section.aiExpanded" },
    llm: { box: "llmBox", toggle: "llmSectionToggle", body: "llmSectionBody",
      status: "llmSectionStatus", key: "orbital.section.llmExpanded" }
  };
  function sectionExpanded(name) { return !!(state.sections && state.sections[name]); }
  function setSectionExpanded(name, expanded, persist) {
    const def = SECTION_DEFS[name];
    if (!def) return;
    if (!state.sections) state.sections = { ai: false, llm: false };
    state.sections[name] = !!expanded;
    const box = $(def.box), toggle = $(def.toggle), body = $(def.body);
    if (box) box.classList.toggle("expanded", !!expanded);
    if (toggle) toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
 if (body) body.inert = !expanded; // hidden controls unreachable
    if (persist !== false) {
      try { localStorage.setItem(def.key, expanded ? "1" : "0"); } catch (e) {}
    }
    if (name === "ai" && expanded && typeof refreshProviderCredits === "function") refreshProviderCredits(); // fresh credit on expand
    if (name === "llm") {
 // Fresh status on open; stop idle polling when collapsed
 // (a running download keeps polling + header % either way).
      if (expanded && llmPanelOpen()) refreshLLM();
      else scheduleLLMPoll();
    }
  }
  function initSections() {
    Object.keys(SECTION_DEFS).forEach((name) => {
      const def = SECTION_DEFS[name];
 let expanded = false; // default collapsed, even if storage fails
      try { expanded = localStorage.getItem(def.key) === "1"; } catch (e) {}
      setSectionExpanded(name, expanded, false);
      const toggle = $(def.toggle);
      if (toggle) toggle.addEventListener("click", () =>
        setSectionExpanded(name, !sectionExpanded(name)));
    });
  }
 // Brain and Settings are separate panels. Brain panel:
 // brain select/connect + AI Connect + Local LLM + Brain Update +
 // learned. Settings panel: everything else. Opening one closes
 // the other; guide paths never dead-end at a collapsed section.
  function openPanel(boxId, targetId) {
    state.navPanel = boxId === "settingsBox" ? "navSettings"
      : boxId === "updatesPanelBox" ? "btnUpdateIcon" : "navBrain";
    if (state.mode !== "big") setMode("expanded"); // big: panel in place
    const brain = $("brainPanelBox"), settings = $("settingsBox"), updates = $("updatesPanelBox");
    if (brain) brain.open = boxId === "brainPanelBox";
    if (boxId === "brainPanelBox" && typeof refreshProviderCredits === "function") refreshProviderCredits(); // fresh credit on open
    if (settings) settings.open = boxId === "settingsBox";
    if (updates) updates.open = boxId === "updatesPanelBox";
    const elx = targetId && $(targetId);
    if (elx && elx.scrollIntoView) elx.scrollIntoView({ block: "nearest" });
    if (typeof renderNav === "function") renderNav();
  }
  function openBrainPanel(targetId) { openPanel("brainPanelBox", targetId); }
  function openSettingsPanel(targetId) { openPanel("settingsBox", targetId); }
  function openUpdatesPanel(targetId) { openPanel("updatesPanelBox", targetId); }
 // Nav entries are true toggles: click expands, click again
 // minimizes back to chat (Settings/Brain/Update alike).
  function togglePanel(boxId) {
    const box = $(boxId);
    if (box && box.open) { closePanels(); focusComposer(); return; }
    openPanel(boxId);
  }
  function openBrainSection(name, targetId) {
 // AI Connect / Local LLM live in the Brain panel, not Settings.
    openBrainPanel(targetId);
    if (name) setSectionExpanded(name, true);
    const def = name && SECTION_DEFS[name];
    const elx = (targetId && $(targetId)) || (def && $(def.box));
    if (elx && elx.scrollIntoView) elx.scrollIntoView({ block: "nearest" });
    if (typeof renderNav === "function") renderNav();
  }
  function setSectionStatus(name, text) {
    const def = SECTION_DEFS[name];
    const elx = def && $(def.status);
    if (elx) elx.textContent = text || "";
    const toggle = def && $(def.toggle);
    if (toggle) toggle.title = text || ""; // full text when truncated
  }
  function renderAISectionStatus() {
    const providers = state.aiProviders || [];
    const waiting = providers.find((p) => p.oauthState === "waiting");
    if (waiting) { setSectionStatus("ai", t("ai_waiting")); return; }
    const active = providers.find((p) => p.active);
    if (active) {
      let text = brainDisplayName(active, false) + " \u00b7 " + t("ai_active");
      if (active.model) text += " \u00b7 " + prettyModel(active.model);
      setSectionStatus("ai", text);
      return;
    }
 // Muse "connected" in providers is only MuseEnabled (bridge
 // connecting counts); the brain selector is the truth for it.
    const connected = providers.filter((p) => p.connected && p.id !== "orbital" && p.auth !== "bridge");
    if (connected.length === 1) {
      setSectionStatus("ai",
        t("ai_summary_connected", { n: brainDisplayName(connected[0], false) }));
    } else if (connected.length > 1) {
      setSectionStatus("ai",
        t("ai_summary_connected_count", { n: connected.length }));
    } else if (providers.some((p) => p.keySaved && p.auth !== "bridge")) {
      setSectionStatus("ai", t("ai_key_saved"));
    } else {
      setSectionStatus("ai", t("ai_summary_none"));
    }
  }
  function renderLLMSectionStatus() {
    const llm = state.llm;
    if (!llm) { setSectionStatus("llm", t("llm_loading")); return; }
    const dl = llm.downloading;
    if (llmDownloadActive(dl)) {
      let pct = Number(dl.percent);
      if (!isFinite(pct) && dl.bytesTotal > 0) pct = dl.bytesDone / dl.bytesTotal * 100;
      pct = Math.max(0, Math.min(100, Math.round(pct || 0)));
      const item = (llm.catalog || []).find((c) => c.id === dl.id);
      setSectionStatus("llm", t("llm_downloading", {
        n: item ? item.name : llmPrettyName(dl.id), pct: pct
      }));
      return;
    }
    const inst = (llm.installed || []).find((m) => m.selected || m.loaded);
    const cat = (llm.catalog || []).find((c) => c.selected);
    const name = llm.loadedModel || llm.selectedModel;
    if (name || inst || cat) {
      const parts = [inst && inst.name ? inst.name :
        cat && cat.name ? cat.name : llmPrettyName(name)];
      const size = fmtLLMSize((inst && inst.sizeBytes) || (cat && cat.sizeBytes));
      if (size) parts.push(size);
      if (cat && cat.minRamGb) parts.push(t("llm_needs_ram", { size: cat.minRamGb }));
      else if (llm.totalRamGb) {
        parts.push(t("llm_ram_total", {
          size: Math.round(Number(llm.totalRamGb) * 10) / 10
        }));
      }
      if (llm.loadedModel) parts.push(t("llm_loaded_badge"));
      setSectionStatus("llm", parts.filter(Boolean).join(" \u00b7 "));
      return;
    }
    const count = (llm.installed || []).length;
    setSectionStatus("llm", count
      ? t("llm_summary_installed", { n: count })
      : t("llm_summary_none"));
  }

 // ---------- AI Connect (Brain panel, collapsed section) ----------
  function el(tag, cls, text) {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text != null) n.textContent = text;
    return n;
  }
 // API credit lives ONLY in the Brain panel provider cards
 // (never orb/header). Backend credit: {supported, remaining,
 // used, currency, noteEn/noteBn, fetchedAt, low}. fetchedAt may
 // be epoch seconds/ms or an ISO string; shown as local HH:MM.
  function creditAsOf(fetchedAt) {
    let ms = NaN;
    if (typeof fetchedAt === "number") ms = fetchedAt;
    else if (typeof fetchedAt === "string" && fetchedAt.trim() !== "") {
      ms = /^\d+(\.\d+)?$/.test(fetchedAt.trim())
        ? Number(fetchedAt) : Date.parse(fetchedAt);
    }
    if (!isFinite(ms) || ms <= 0) return "";
 if (ms < 1e12) ms *= 1000; // epoch seconds -> ms
    const d = new Date(ms);
    if (isNaN(d.getTime())) return "";
    const hh = String(d.getHours()).padStart(2, "0");
    const mm = String(d.getMinutes()).padStart(2, "0");
    return t("credit_as_of", { n: hh + ":" + mm });
  }
  function paintCreditLine(creditLine, c) {
    if (!c) { creditLine.textContent = ""; creditLine.classList.remove("low"); return; }
    let txt = "";
    if (c.supported) {
      const cur = c.currency === "USD" ? "$" : (c.currency ? c.currency + " " : "");
      txt = c.remaining != null ? t("credit_left", { n: cur + Number(c.remaining).toFixed(2) }) : "";
      if (c.used != null) txt += (txt ? " · " : "") + t("credit_used", { n: cur + Number(c.used).toFixed(2) });
      if (!txt) txt = (state.lang === "bn" ? c.noteBn : c.noteEn) || "";
    } else {
      txt = (state.lang === "bn" ? c.noteBn : c.noteEn) || "";
    }
    const asOf = creditAsOf(c.fetchedAt);
    if (asOf) txt += (txt ? " · " : "") + asOf;
    creditLine.classList.toggle("low", !!c.low);
    if (c.low) txt += (txt ? " · " : "") + t("credit_low");
    creditLine.textContent = txt;
  }
 const creditInflight = {}; // provider -> promise (dedupe refreshes)
  function fetchCreditLine(creditLine) {
    const provider = creditLine && creditLine.dataset
      ? creditLine.dataset.provider : "";
    if (!provider) return;
    if (creditInflight[provider]) {
 // A fetch is already running: paint this (newer) line from it.
      creditInflight[provider].then((c) => {
        if (creditLine.isConnected !== false) paintCreditLine(creditLine, c);
      });
      return;
    }
    creditInflight[provider] = api("/api/ai/credits", "POST", { provider: provider })
      .then((d) => (d && d.credit) || null)
      .catch(() => null)
      .then((c) => {
        delete creditInflight[provider];
        if (creditLine.isConnected !== false) paintCreditLine(creditLine, c);
        return c;
      });
  }
 // Targeted refresh of the visible Brain-panel credit lines
 // (Brain panel open / AI Connect expand) without a full rerender.
  function refreshProviderCredits() {
    const list = $("aiProviderList");
    if (!list || !list.querySelectorAll) return;
    list.querySelectorAll(".provider-credit").forEach(fetchCreditLine);
  }
  function renderAIProviders() {
    renderAISectionStatus();
    const list = $("aiProviderList");
    if (!list) return;
 // Preserve typed inputs + open details across poll rerenders.
    const savedInputs = {};
    list.querySelectorAll("input").forEach((inp, i) => { if (inp.value) savedInputs[i] = inp.value; });
    const openIdx = [];
    list.querySelectorAll("details").forEach((d, i) => { if (d.open) openIdx.push(i); });
    while (list.firstChild) list.removeChild(list.firstChild);
    (state.aiProviders || []).forEach((p) => {
      const card = el("div", "provider-card");
 // One-line row: name + status badge. Description and config inputs
 // are collapsed so the list never stretches the panel (v3.6 photo).
      const head = el("div", "provider-head");
      const museOpt = p.id === "muse" && state.brainSelector
        ? (state.brainSelector.options || []).find((o) => o.id === "muse") : null;
      const showCheck = p.id === "muse" ? !!(museOpt && museOpt.connected) : p.connected;
      head.appendChild(el("h4", "provider-name",
        brainDisplayName(p, false) + (showCheck ? " ✓" : "")));
      if (p.active) head.appendChild(el("span", "badge saved", t("ai_active")));
      else if (p.keySaved && p.auth !== "bridge") {
        head.appendChild(el("span", "badge saved", t("ai_key_saved")));
      }
      card.appendChild(head);
      if ((p.connected || p.keySaved) && ["openrouter","openai","anthropic","gemini","huggingface","openai-compatible"].indexOf(p.id) !== -1) {
        const creditLine = el("p", "muted provider-credit", t("credit_loading"));
        creditLine.dataset.provider = p.id;
        card.appendChild(creditLine);
        fetchCreditLine(creditLine);
      }
      const config = el("details", "provider-config");
      config.appendChild(el("summary", "", t("ai_configure")));
      const help = state.lang === "bn" ? p.helpBn : p.helpEn;
      if (help) config.appendChild(el("p", "muted provider-help", help));
      const inputs = {};
      const addInput = (key, type, ph, val) => {
        const input = document.createElement("input");
        input.type = type; input.placeholder = ph; input.value = val || "";
        input.autocomplete = "off";
        inputs[key] = input;
        config.appendChild(input);
        return input;
      };
      const editable = ["openrouter","huggingface","gemini","openai","anthropic","ollama","openai-compatible"].indexOf(p.id) !== -1;
      if (editable) {
        addInput("baseUrl", "text", t("ai_base_ph"), p.baseUrl);
 // model picker: pick a specific model (OpenRouter etc.),
 // not only auto; custom name still typeable below.
        if (Array.isArray(p.modelOptions) && p.modelOptions.length) {
          const sel = document.createElement("select");
          sel.className = "model-select";
          sel.setAttribute("aria-label", t("ai_model_pick"));
          const catalog = {};
          (p.modelCatalog || []).forEach((mi) => { catalog[mi.id] = mi; });
          const meta = (info) => {
            if (!info) return "";
            const bits = [];
            if (info.recommended) bits.push(t("model_recommended"));
            if (info.speed) bits.push(info.speed);
            if (info.cost) bits.push(info.cost);
            if (info.vision) bits.push(t("model_vision"));
            if (info.bangla) bits.push(t("model_bangla"));
            return bits.length ? " · " + bits.join(" · ") : "";
          };
          p.modelOptions.forEach((m) => {
            const o = document.createElement("option");
            const info = catalog[m];
            o.value = m;
            o.textContent = (info ? info.name : prettyModel(m)) +
              (modelBadge(m, info) ? " · " + modelBadge(m, info) : "") + meta(info);
            sel.appendChild(o);
          });
          (p.modelCatalog || []).forEach((info) => {
            if (!info.unavailable) return;
            const o = document.createElement("option");
 o.disabled = true; // greyed with reason, never selectable
            o.textContent = info.name + " — " + info.unavailable;
            sel.appendChild(o);
          });
          const custom = document.createElement("option");
          custom.value = "__custom"; custom.textContent = t("ai_model_custom");
          sel.appendChild(custom);
          sel.value = p.modelOptions.indexOf(p.model) !== -1 ? p.model : "__custom";
          inputs.modelSelect = sel;
          config.appendChild(sel);
          const modelInput = addInput("model", "text", t("ai_model_ph"), p.model);
 // Raw model ID stays out of the normal UI: the text field
 // only appears for a custom model.
          const syncModelInput = () => {
            modelInput.classList.toggle("hidden", sel.value !== "__custom");
          };
          syncModelInput();
          const verified = (p.modelCatalog || []).map((mi) => mi.verifiedAt).filter(Boolean)[0];
          if (verified) config.appendChild(el("p", "muted", t("model_verified", { size: verified })));
          sel.addEventListener("change", async () => {
            if (sel.value === "__custom") { syncModelInput(); return; }
            const prevModel = p.model;
            modelInput.value = sel.value;
            syncModelInput();
 // picking a model with a saved credential
 // saves -> tests -> selects it as the brain. Failure
 // reverts the picker; no credential = just stage it.
            const hasCredential = p.keySaved || p.connected ||
              (inputs.apiKey && inputs.apiKey.value.trim() !== "");
            if (!hasCredential) return;
            sel.disabled = true;
            const ok = await providerSaveTestSelect(p.id, collect());
            sel.disabled = false;
            if (!ok) {
 // Backend kept the picked model (a failed test does
 // not roll it back): show backend truth, not a
 // visual revert to prevModel the server no longer has.
              const bp = (state.aiProviders || []).find((x) => x.id === p.id);
              const curModel = (bp && bp.model) || prevModel;
              sel.value = p.modelOptions.indexOf(curModel) !== -1
                ? curModel : "__custom";
              modelInput.value = curModel || "";
              syncModelInput();
            }
          });
          modelInput.addEventListener("input", () => {
            sel.value = p.modelOptions.indexOf(modelInput.value) !== -1
              ? modelInput.value : "__custom";
          });
        } else {
          addInput("model", "text", t("ai_model_ph"), p.model);
        }
      }
      if (p.needsClientId) addInput("clientId", "text", t("ai_client_id_ph"), p.clientId);
      if (p.needsClientSecret) addInput("clientSecret", "password", t("ai_client_secret_ph"), "");
      if (p.needsProject) addInput("projectId", "text", t("ai_project_ph"), p.projectId);
      if (p.auth === "api_key" || p.auth === "none_or_key" || p.auth === "oauth_or_key") {
        addInput("apiKey", "password", p.id === "huggingface" ? t("ai_hf_token_ph") : t("ai_key_ph"), ""); // masked, never echoed back
      }
      if (p.oauthState === "waiting") card.appendChild(el("p", "muted", t("ai_waiting")));
      if (p.oauthError) card.appendChild(el("p", "muted", p.oauthError));
      const row = el("div", "inline-row");
      const btn = (label, cls, fn) => {
        const b = el("button", "btn small " + cls.replace(" grow", ""), label);
        b.type = "button";
        b.addEventListener("click", fn);
        row.appendChild(b);
        return b;
      };
      const collect = () => ({
        provider: p.id,
        baseUrl: inputs.baseUrl ? inputs.baseUrl.value : "",
        model: inputs.model ? inputs.model.value : "",
        apiKey: inputs.apiKey ? inputs.apiKey.value : "",
        clientId: inputs.clientId ? inputs.clientId.value : "",
        clientSecret: inputs.clientSecret ? inputs.clientSecret.value : "",
        projectId: inputs.projectId ? inputs.projectId.value : ""
      });
      const refresh = (data) => {
        if (data && data.providers) { state.aiProviders = data.providers; renderAIProviders(); refreshBrainSelector(); }
        if (data && (data.message || data.messageBn)) showToast(pickMsg(data));
        if (data && data.error) showToast(pickError(data.error));
      };
      if (p.id === "huggingface") {
        btn(t("ai_hf_get_token"), "primary grow", async () => {
          await ensureResumed();
          config.open = true;
          refresh(await api("/api/ai/hf-token-page", "POST", {}).catch(() => ({})));
          if (inputs.apiKey) inputs.apiKey.focus();
        });
      } else if (p.auth === "oauth" || p.auth === "oauth_or_key") {
        btn(state.lang === "bn" ? t("ai_login") + " — " + p.name : (p.loginLabel || t("ai_login")), "primary grow", async () => {
          await ensureResumed();
          const saved = await api("/api/ai/save", "POST", collect()).catch(() => ({}));
          if (saved && saved.ok === false) { refresh(saved); return; }
          refresh(await api("/api/ai/oauth/start", "POST", { provider: p.id }).catch(() => ({})));
          pollAIProviders();
        });
        if (p.oauthState === "waiting") {
          btn(t("ai_cancel_login"), "secondary", async () =>
            refresh(await api("/api/ai/oauth/cancel", "POST", { provider: p.id }).catch(() => ({}))));
        }
      }
      if (editable) {
        btn(t("ai_save"), "secondary grow", async () =>
          refresh(await api("/api/ai/save", "POST", collect()).catch(() => ({}))));
      }
      if (p.id !== "orbital") {
        btn(t("ai_test"), "secondary", async () => {
          if (editable) { const sv = await api("/api/ai/save", "POST", collect()).catch(() => ({}));
            if (sv && sv.ok === false) { refresh(sv); return; } }
          refresh(await api("/api/ai/test", "POST", { provider: p.id }).catch(() => ({})));
        });
      }
      if (p.connected && p.id !== "orbital" && p.auth !== "bridge") {
        btn(t("ai_disconnect"), "secondary", async () =>
          refresh(await api("/api/ai/disconnect", "POST", { provider: p.id }).catch(() => ({}))));
      }
      if (Object.keys(inputs).length) card.appendChild(config);
      card.appendChild(row);
      list.appendChild(card);
    });
    list.querySelectorAll("input").forEach((inp, i) => {
      if (savedInputs[i] && !inp.value) inp.value = savedInputs[i];
    });
    list.querySelectorAll("details").forEach((d, i) => { if (openIdx.indexOf(i) !== -1) d.open = true; });
  }
  let aiPollTimer = null;
  function pollAIProviders() {
    if (aiPollTimer) return;
    let tries = 0;
    aiPollTimer = setInterval(async () => {
      if (document.hidden) return;
      tries++;
      const data = await api("/api/ai/providers", "GET", null, timeoutSignal(4000)).catch(() => null);
      if (data && data.providers) {
        state.aiProviders = data.providers;
        renderAIProviders();
        const waiting = data.providers.some((p) => p.oauthState === "waiting");
        if (!waiting || tries > 90) { clearInterval(aiPollTimer); aiPollTimer = null; }
      } else if (tries > 90) { clearInterval(aiPollTimer); aiPollTimer = null; }
 }, 3000); // no sub-second polling
  }


 // ---------- Local LLM (GGUF) model manager ----------
 // Polls ONLY while the Brain panel is open or a download runs —
 // never idle polling (battery). Progress updates in place; the
 // lists rebuild only when their signature changes, so a poll can
 // never eat a tap or steal focus from the add-path input (which
 // lives in static HTML and is never rebuilt).
  let llmPollTimer = null;
  let llmRenderSig = "";
 let llmBusy = false; // a POST action is in flight
  let llmGpuBusy = false;
  let llmPrevDownloadId = "";
  let llmCancelRequested = false;
  let llmCancelAt = 0;
  let llmLastErrorKey = "";

  function fmtLLMSize(bytes) {
    const b = Number(bytes) || 0;
    if (b <= 0) return "";
    if (b >= 1073741824) {
      return t("llm_size_gb", { size: (b / 1073741824).toFixed(1).replace(/\.0$/, "") });
    }
    return t("llm_size_mb", { size: Math.max(1, Math.round(b / 1048576)) });
  }
  function llmPrettyName(name) {
    return prettyModel(String(name || "").replace(/\.gguf$/i, ""));
  }
  function llmDownloadActive(dl) {
    if (!dl || !dl.id) return false;
    const st = String(dl.state || "downloading");
    return ["done", "error", "failed", "cancelled", "canceled",
      "idle", "complete", "completed"].indexOf(st) === -1;
  }
  function llmPanelOpen() {
    const box = $("brainPanelBox"); // Local LLM lives in Brain panel
    return !!(box && box.open);
  }
  function llmSectionOpen() {
    return llmPanelOpen() && sectionExpanded("llm");
  }
  function llmErrorText(err) {
    if (!err) return "";
    return typeof err === "string" ? pickError(err) : pickMsg(err);
  }

  function renderLLM() {
    const statusEl = $("llmStatus");
    if (!statusEl) return;
    const llm = state.llm;
    const dl = llm && llm.downloading;
    const dlActive = llmDownloadActive(dl);
    if (!llm) {
      renderLLMSectionStatus();
      statusEl.textContent = t("llm_loading");
      $("llmDownloadBox").classList.add("hidden");
      $("btnLlmGpu").classList.add("hidden");
      $("btnLlmUnload").classList.add("hidden");
      if (llmRenderSig !== "loading|" + state.lang) {
        llmRenderSig = "loading|" + state.lang;
        $("llmCatalog").replaceChildren();
        $("llmInstalled").replaceChildren();
      }
      return;
    }
    let status = llm.loadedModel
      ? t("llm_status_loaded", { n: llmPrettyName(llm.loadedModel) })
      : llm.selectedModel
        ? t("llm_status_selected", { n: llmPrettyName(llm.selectedModel) })
        : t("llm_status_none");
    if (!llm.engineReady) status += " " + t("llm_engine_setup");
    statusEl.textContent = status;
    renderLLMSectionStatus();
    $("llmHint").textContent = t("llm_hint") + (llm.totalRamGb
      ? " · " + t("llm_ram_total", { size: Math.round(Number(llm.totalRamGb) * 10) / 10 })
      : "");
 // Thin progress bar + Cancel, updated in place every poll.
    $("llmDownloadBox").classList.toggle("hidden", !dlActive);
    if (dlActive) {
      let pct = Number(dl.percent);
      if (!isFinite(pct) && dl.bytesTotal > 0) pct = dl.bytesDone / dl.bytesTotal * 100;
      pct = Math.max(0, Math.min(100, Math.round(pct || 0)));
      const item = (llm.catalog || []).find((c) => c.id === dl.id);
      let label = t("llm_downloading", {
        n: item ? item.name : llmPrettyName(dl.id), pct: pct
      });
      if (dl.bytesTotal > 0) {
        label += " · " + fmtLLMSize(dl.bytesDone) + " / " + fmtLLMSize(dl.bytesTotal);
      }
      $("llmProgressBar").style.width = pct + "%";
      $("llmProgressTrack").setAttribute("aria-valuenow", String(pct));
      $("llmProgressLabel").textContent = label;
    }
    const gpuBtn = $("btnLlmGpu");
    const showGpu = !!llm.gpuAvailable && !llm.gpuEngineInstalled;
    gpuBtn.classList.toggle("hidden", !showGpu);
    if (showGpu) {
      gpuBtn.textContent = llmGpuBusy
        ? t("llm_gpu_downloading")
        : t("llm_gpu_btn", { size: fmtLLMSize(31 * 1048576) });
      gpuBtn.disabled = llmBusy || llmGpuBusy || dlActive;
    }
    const unloadBtn = $("btnLlmUnload");
    unloadBtn.classList.toggle("hidden", !llm.loadedModel);
    unloadBtn.disabled = llmBusy;
    $("btnLlmAdd").disabled = llmBusy;
 // Lists: rebuild only on a real change (not on progress ticks).
    const sig = JSON.stringify([
      state.lang, llmBusy, dlActive ? dl.id : "",
      llm.selectedModel || "", llm.loadedModel || "",
      (llm.catalog || []).map((c) => [c.id, c.installed, c.selected, c.fit]),
      (llm.installed || []).map((m) => [m.file, m.selected, m.loaded])
    ]);
    if (sig === llmRenderSig) return;
    llmRenderSig = sig;
    const fitKey = { good: "llm_fit_good", tight: "llm_fit_tight", "too-big": "llm_fit_too_big" };
    const catalogEl = $("llmCatalog");
    catalogEl.replaceChildren();
    if (!(llm.catalog || []).length) {
      catalogEl.appendChild(el("p", "muted", t("llm_catalog_none")));
    }
    (llm.catalog || []).forEach((item) => {
      const card = el("div", "llm-card");
      const head = el("div", "llm-head");
      head.appendChild(el("h4", "llm-name", item.name || item.id));
      if (item.recommended) head.appendChild(el("span", "badge saved", t("llm_recommended")));
      if (fitKey[item.fit]) {
        head.appendChild(el("span", "badge fit-" + item.fit, t(fitKey[item.fit])));
      }
      card.appendChild(head);
      const meta = [
        fmtLLMSize(item.sizeBytes),
        item.params ? String(item.params) : "",
        item.quant ? String(item.quant) : "",
        item.minRamGb ? t("llm_needs_ram", { size: item.minRamGb }) : "",
        item.license ? t("llm_license", { n: scrub(item.license) }) : ""
      ].filter(Boolean).join(" · ");
      if (meta) card.appendChild(el("p", "llm-meta", meta));
      const row = el("div", "inline-row");
      if (item.installed) {
        row.appendChild(el("span", "badge saved",
          item.selected ? t("ai_active") : t("llm_installed")));
      } else {
        const size = fmtLLMSize(item.sizeBytes);
        const btn = el("button", "btn small primary",
          size ? t("llm_download_size", { size: size }) : t("download"));
        btn.type = "button";
        btn.disabled = llmBusy || dlActive;
        btn.addEventListener("click", () => llmDownload(item));
        row.appendChild(btn);
      }
      card.appendChild(row);
      catalogEl.appendChild(card);
    });
    const installedEl = $("llmInstalled");
    installedEl.replaceChildren();
    if (!(llm.installed || []).length) {
      installedEl.appendChild(el("p", "muted", t("llm_installed_none")));
    }
    (llm.installed || []).forEach((m) => {
      const card = el("div", "llm-card");
      const head = el("div", "llm-head");
      head.appendChild(el("h4", "llm-name", m.name || llmPrettyName(m.file)));
      if (m.selected) head.appendChild(el("span", "badge saved", t("ai_active")));
      if (m.loaded) head.appendChild(el("span", "badge", t("llm_loaded_badge")));
      if (m.vision) head.appendChild(el("span", "badge", t("llm_vision")));
      card.appendChild(head);
      const size = fmtLLMSize(m.sizeBytes);
      if (size) card.appendChild(el("p", "llm-meta", size));
      const row = el("div", "inline-row");
      const useBtn = el("button", "btn small " + (m.selected ? "secondary" : "primary"),
        t("llm_use"));
      useBtn.type = "button";
      useBtn.disabled = llmBusy || !!m.selected;
      useBtn.addEventListener("click", () => llmSelect(m));
      row.appendChild(useBtn);
      const delBtn = el("button", "btn small secondary", t("llm_delete"));
      delBtn.type = "button";
      delBtn.disabled = llmBusy;
      delBtn.addEventListener("click", () => llmDelete(m));
      row.appendChild(delBtn);
      card.appendChild(row);
      installedEl.appendChild(card);
    });
  }

  function applyLLMStatus(llm) {
    if (!llm || typeof llm !== "object") return;
    state.llm = llm;
    const dl = llm.downloading;
    const active = llmDownloadActive(dl);
    if (llmPrevDownloadId && !active) {
 // A download we were watching just finished.
      if (llmCancelRequested) {
        llmCancelRequested = false;
        showToast(t("llm_download_cancelled"));
      } else if (dl && (dl.state === "error" || dl.state === "failed" || dl.error)) {
        showToast(llmErrorText(dl.error) || t("llm_download_failed"));
      } else if (/gpu/i.test(llmPrevDownloadId)) {
        showToast(t("llm_gpu_done"));
      } else {
        showToast(t("llm_download_done"));
        refreshBrainSelector();
      }
    } else if (dl && !active && (dl.state === "error" || dl.state === "failed")) {
 // Failed before we ever saw it running: say so once, not per poll.
      const key = String(dl.id) + "|" + llmErrorText(dl.error);
      if (key !== llmLastErrorKey) {
        llmLastErrorKey = key;
        showToast(llmErrorText(dl.error) || t("llm_download_failed"));
      }
    }
    llmPrevDownloadId = active ? String(dl.id) : "";
    renderLLM();
    scheduleLLMPoll();
  }

  async function refreshLLM() {
    const d = await api("/api/llm/status", "GET", null,
      timeoutSignal(4000)).catch(() => null);
    if (d && d.llm) applyLLMStatus(d.llm);
 else scheduleLLMPoll(); // keep watching while open/downloading
    return d;
  }

  function scheduleLLMPoll() {
    if (llmPollTimer) { clearTimeout(llmPollTimer); llmPollTimer = null; }
    const downloading = !!(state.llm && llmDownloadActive(state.llm.downloading));
 if (!llmSectionOpen() && !downloading && !llmGpuBusy) return; // no idle polling
    llmPollTimer = setTimeout(async () => {
      llmPollTimer = null;
      if (document.hidden) { scheduleLLMPoll(); return; }
      await refreshLLM();
    }, downloading || llmGpuBusy ? 700 : 3000);
  }

 // Shared POST helper: applies returned status, honest error toast.
  async function llmAction(path, body, failKey) {
    if (llmBusy) return null;
    llmBusy = true;
    llmRenderSig = "";
    renderLLM();
 scheduleLLMPoll(); // progress keeps moving even if the POST blocks
    const failToast = (d) => {
 // A user-cancelled download already got its own toast.
      if (path === "/api/llm/download" && Date.now() - llmCancelAt < 20000) return;
      showToast((d && (pickMsg(d) || pickError(d.error))) || t(failKey || "error_generic"));
    };
    try {
      const d = await api(path, "POST", body || {});
      if (d && d.llm) applyLLMStatus(d.llm);
      else await refreshLLM();
      if (d && d.brainSelector) {
        state.brainSelector = d.brainSelector;
        renderBrainSelector();
      }
      if (d && d.ok === false) { failToast(d); return null; }
      return d || {};
    } catch (e) {
      failToast(e && e.data);
      await refreshLLM().catch(() => {});
      return null;
    } finally {
      llmBusy = false;
      llmRenderSig = "";
      renderLLM();
      scheduleLLMPoll();
    }
  }

  async function llmDownload(item) {
 // Size is on the button AND in this confirm, before any consent.
    let msg = t("llm_download_confirm", {
      n: item.name || item.id, size: fmtLLMSize(item.sizeBytes)
    });
    if (item.fit === "too-big" && item.minRamGb) {
      msg += " " + t("llm_fit_too_big") + " — " +
        t("llm_needs_ram", { size: item.minRamGb }) + ".";
    }
    if (!await confirmDialog({ message: msg, tier: 2,
      consequence: t("confirm_download_consequence"), reversible: true })) return;
    llmCancelRequested = false;
    await llmAction("/api/llm/download",
      { id: item.id, consent: true }, "llm_download_failed");
    scheduleLLMPoll();
  }

  async function llmCancelDownload() {
    llmCancelRequested = true;
    llmCancelAt = Date.now();
    await api("/api/llm/download/cancel", "POST", {}).catch(() => null);
    await refreshLLM();
 // If the transition toast already fired, the flag is cleared.
    if (llmCancelRequested &&
        !(state.llm && llmDownloadActive(state.llm.downloading))) {
      llmCancelRequested = false;
      showToast(t("llm_download_cancelled"));
    }
  }

  async function llmSelect(m) {
    const d = await llmAction("/api/llm/select", { file: m.file }, "error_generic");
    if (d) {
 refreshBrainSelector(); // brain selection is now Local LLM
      showToast(t("brain_selected", { n: t("brain_short_llm") }), true);
    }
  }

  async function llmDelete(m) {
    const name = m.name || llmPrettyName(m.file);
    if (!await confirmDialog({ message: t("llm_delete_confirm", { n: name }), tier: 3,
      consequence: t("confirm_delete_consequence"), reversible: false })) return;
    const d = await llmAction("/api/llm/delete", { file: m.file }, "error_generic");
    if (d) { showToast(t("llm_deleted")); refreshBrainSelector(); }
  }

  async function llmAddOwn() {
    const input = $("llmAddPath");
    const path = String(input.value || "").trim();
    if (!path || !/\.gguf$/i.test(path)) {
      showToast(t("llm_add_invalid"));
      input.focus();
      return;
    }
    const d = await llmAction("/api/llm/add", { path: path }, "llm_add_invalid");
    if (d) {
      input.value = "";
      showToast(t("llm_added"));
      refreshBrainSelector();
    }
  }

  async function llmGpuEngine() {
    if (llmGpuBusy || llmBusy) return;
 const size = fmtLLMSize(31 * 1048576); // ~31 MB, shown before consent
    if (!await confirmDialog({ message: t("llm_gpu_confirm", { size: size }), tier: 2,
      consequence: t("confirm_download_consequence"), reversible: true })) return;
    llmGpuBusy = true;
    renderLLM();
    scheduleLLMPoll();
    try {
      const d = await api("/api/llm/gpu-engine", "POST", { consent: true });
      if (d && d.llm) applyLLMStatus(d.llm);
      else await refreshLLM();
      if (d && d.ok === false) {
        showToast(pickMsg(d) || pickError(d.error) || t("llm_gpu_failed"));
      } else if (state.llm && state.llm.gpuEngineInstalled) {
        showToast(t("llm_gpu_done"));
      }
 // Otherwise it downloads in the background: polling shows the
 // progress bar and the button hides itself when installed.
    } catch (e) {
      const d = e && e.data;
      showToast((d && (pickMsg(d) || pickError(d.error))) || t("llm_gpu_failed"));
      await refreshLLM().catch(() => {});
    } finally {
      llmGpuBusy = false;
      renderLLM();
      scheduleLLMPoll();
    }
  }

  async function llmUnload() {
    const d = await llmAction("/api/llm/unload", {}, "error_generic");
    if (d) showToast(t("llm_unloaded"));
  }

 // ---------- Brain update: one click ----------
 // Click = check latest -> download (progress) -> verify -> auto
 // install -> confirm latest. No manual brain add/file steps.
  function showBrainUpdate(st) {
    if (!st) return;
    state.brainUpdate = st;
    if (st.currentVersion) {
      $("brainCurrentVersion").textContent =
        t("brain_current", { version: st.currentVersion });
    }
    let brainMsg = pickMsg(st) || t("brain_update_idle");
    if (st.available && st.assetSize > 104857600) {
      brainMsg += " " + t("brain_update_size_wifi",
        { size: (st.assetSize / 1073741824).toFixed(1) });
    }
    $("brainUpdateMessage").textContent = brainMsg;
    renderThinProgress("brain", st);
    $("btnBrainRollback").classList.toggle("hidden", !st.canRollback);
  }
  let brainUpdateBusy = false;
  async function brainUpdateOneClick() {
    if (brainUpdateBusy) return;
    brainUpdateBusy = true;
    const btn = $("btnBrainUpdate");
    btn.disabled = true;
    $("brainUpdateMessage").textContent = t("brain_update_checking");
    renderThinProgress("brain", { phase: "checking" });
    const poll = setInterval(async () => {
      const d = await api("/api/brains/update/status", "GET", null,
        timeoutSignal(3000)).catch(() => null);
      const st = d && d.brainUpdate;
      if (!st) return;
      renderThinProgress("brain", st);
      if (st.phase === "downloading") {
        $("brainUpdateMessage").textContent =
          t("brain_update_downloading", { pct: st.downloadPercent || 0 });
      } else if (st.phase === "verifying" || st.phase === "installing") {
        $("brainUpdateMessage").textContent = t("brain_update_installing");
      }
    }, 500);
    try {
      const d = await api("/api/brains/update", "POST", {});
      if (d.brainUpdate) showBrainUpdate(d.brainUpdate);
      if (d.error && !(d.brainUpdate && pickMsg(d.brainUpdate))) {
        $("brainUpdateMessage").textContent = t("brain_update_failed");
      }
    } catch (e) {
      $("brainUpdateMessage").textContent = t("brain_update_failed");
    } finally {
      clearInterval(poll);
      btn.disabled = false;
      brainUpdateBusy = false;
    }
  }
  async function brainRollback() {
    if (brainUpdateBusy) return;
    brainUpdateBusy = true;
    try {
      const d = await api("/api/brains/update/rollback", "POST", {});
      if (d.brainUpdate) showBrainUpdate(d.brainUpdate);
      if (d.error && !(d.brainUpdate && pickMsg(d.brainUpdate))) {
        $("brainUpdateMessage").textContent = t("brain_update_failed");
      }
    } catch (e) {
      $("brainUpdateMessage").textContent = t("brain_update_failed");
    } finally {
      brainUpdateBusy = false;
    }
  }

 // ---------- wake word (isolated; failure never breaks voice/chat) ----------
 // Generation counter: stopWake() bumps wakeGen, so any in-flight
 // getUserMedia / listen / wake-check await that resolves afterwards
 // is stale — it kills any stream it just opened and never reschedules,
 // triggers, or reopens the mic. Manual mode / Stop = mic fully off.
  let wakeTimer = null, wakeStream = null, wakeCtx = null, wakeBusy = false;
 let wakeGen = 0, wakeFailures = 0; // error backoff: no 250ms mic retry storm
  function wakeEnabled() {
    return state.config.voiceMode === "wake" && !!state.config.wakeWord &&
      !!state.config.wakeConsent && !state.stopped && !state.liveVoice;
  }
  function renderWake() {
    const on = state.config.voiceMode === "wake" && !!(state.config.wakeWord && state.config.wakeConsent);
    const dot = $("wakeDot");
    if (dot) dot.classList.toggle("hidden", !on); // dot only in wake mode
    const rw = $("voiceModeWake"), rm = $("voiceModeManual");
    if (rw) rw.checked = on;
    if (rm) rm.checked = !on;
  }
  function releaseWakeMic() {
    if (wakeStream) { wakeStream.getTracks().forEach((tr) => tr.stop()); wakeStream = null; }
    if (wakeCtx) { wakeCtx.close().catch(() => {}); wakeCtx = null; }
  }
  function stopWake() {
 wakeGen++; // invalidate every in-flight wake await
    if (wakeTimer) { clearTimeout(wakeTimer); wakeTimer = null; }
    releaseWakeMic();
    renderWake();
  }
 // Suspend (not disable) wake while manual voice / a wake command owns
 // the mic: no dual mic, and wake resumes by itself once recording,
 // speech and work are all done. Stop/Manual clear this timer via
 // stopWake(), so a suspension can never resurrect a stopped mic.
  function suspendWakeForVoice() {
    stopWake();
    if (wakeEnabled()) scheduleWake(3000);
  }
  function scheduleWake(delay) {
 if (wakeTimer) return; // one pending wake check only
    wakeTimer = setTimeout(() => { wakeTimer = null; startWakeIfEnabled(); }, delay);
  }
  async function wakeLoop() {
 if (wakeBusy) { scheduleWake(300); return; } // single-flight, claimed before any await
 if (!wakeEnabled()) { stopWake(); return; } // manual/stopped: mic fully off
    if (state.recording || speaking || state.busy || micTesting) {
 releaseWakeMic(); // never hold a second mic beside manual voice
      scheduleWake(3000);
      return;
    }
    wakeBusy = true;
    const gen = wakeGen;
    let batterySaver = false, wakeHit = false;
    try {
      try {
        if (navigator.getBattery) {
          const b = await navigator.getBattery();
          batterySaver = !b.charging && b.level < 0.2;
        }
      } catch (e) {}
 // battery saver = slower duty cycle (below), never a full
 // stop; hidden/minimized/orb still listens for "Orbital".
      if (gen !== wakeGen || !wakeEnabled()) return;
      if (!wakeStream) {
 // Arm explicit voice session; shell grants only if a real
 // native user action authenticated this session (wake-enable
 // click) or it is a continuation within the session cap.
        try { window.webkit && window.webkit.messageHandlers.orbital.postMessage("voice-session-start"); } catch (e) {}
        const stream = await navigator.mediaDevices.getUserMedia({
          audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }
        });
        if (gen !== wakeGen || !wakeEnabled()) {
 stream.getTracks().forEach((tr) => tr.stop()); // stopped while permission pending: no leak
          return;
        }
        wakeStream = stream;
        const Ctx = window.AudioContext || window.webkitAudioContext;
        wakeCtx = new Ctx();
        if (wakeCtx.resume) await wakeCtx.resume().catch(() => {});
 if (gen !== wakeGen || !wakeEnabled()) return; // stopWake already released mic/ctx
      }
      const ctx = wakeCtx, stream = wakeStream;
      const source = ctx.createMediaStreamSource(stream);
      const analyser = ctx.createAnalyser(); analyser.fftSize = 512;
      const processor = ctx.createScriptProcessor(4096, 1, 1);
      const chunks = [];
      processor.onaudioprocess = (ev) => {
        if (gen === wakeGen) chunks.push(new Float32Array(ev.inputBuffer.getChannelData(0)));
      };
      source.connect(analyser); source.connect(processor); processor.connect(ctx.destination);
      const buf = new Uint8Array(analyser.frequencyBinCount);
      let maxRms = 0, quietTicks = 0;
 const listenMs = batterySaver ? 1200 : 1600; // duty cycle
      const t0 = Date.now();
      await new Promise((resolve) => {
        const tick = () => {
 if (gen !== wakeGen) { resolve(); return; } // stopped mid-listen: end now
          analyser.getByteTimeDomainData(buf);
          let sum = 0;
          for (let i = 0; i < buf.length; i++) { const v = (buf[i] - 128) / 128; sum += v * v; }
          const rms = Math.sqrt(sum / buf.length);
          maxRms = Math.max(maxRms, rms);
 // Instant feel: speech then ~420ms silence ends chunk early.
          if (maxRms > 0.008 && rms < 0.004 && Date.now() - t0 > 700) quietTicks++; else quietTicks = 0;
          if (Date.now() - t0 >= listenMs || quietTicks >= 3) resolve(); else setTimeout(tick, 140);
        };
        tick();
      });
      try { processor.disconnect(); source.disconnect(); } catch (e) {}
      if (gen !== wakeGen || !wakeEnabled()) return;
 // Energy gate: only speech-like chunks go to whisper keyword check.
 if (maxRms > 0.012 && chunks.length) { // strict: clear voice only
        const wav = encodeWav16k(chunks, ctx.sampleRate);
        const data = await api("/api/voice/wake-check", "POST", {
          audioBase64: bytesToBase64(wav),
 // Energy-derived, NOT ASR confidence: calibrated so normal
 // speech (maxRms ~0.02-0.05) clears the server gate; the
 // exact-token/short-chunk rules do the false-wake work.
          confidence: Math.min(1, 0.65 + maxRms * 3)
        }, timeoutSignal(12000)).catch(() => ({}));
 if (gen !== wakeGen || !wakeEnabled()) return; // stopped/manual meanwhile: never trigger
        if (data && data.wake) {
          if (state.recording || speaking || state.busy || micTesting) {
 releaseWakeMic(); // manual voice already owns the mic
            scheduleWake(3000);
            return;
          }
          wakeHit = true;
 // calling "Orbital" immediately opens + listens.
 // Backend already unhid/expanded the native window.
          stopWake();
          const ackGen = wakeGen;
          setMode("pill"); // wake expands tiny orb -> pill, not full panel
          const cmd = String(data.command || "").trim();
          if (cmd.length > 2) {
 // "Orbital, notepad kholo" — act on the words already said.
            setInterim(t("heard_prefix") + "\u201c" + cmd + "\u201d");
 scheduleWake(3000); // wake resumes after the command finishes
            sendChat(cmd, { fromVoice: true });
          } else {
 // Hey-Google style: short spoken ack, AWAITED to its end,
 // then Listening (starting during speech dropped the
 // session: resumeListening refuses while speaking).
            await speak(state.lang === "bn" ? "হ্যাঁ, বলো" : "Yes, I'm listening");
            if (ackGen !== wakeGen || state.stopped || state.recording) return;
            startVoiceSession();
          }
          return;
        }
      }
      wakeFailures = 0;
    } catch (e) { wakeFailures++; /* isolated: retry later, voice/chat unaffected */ }
    finally { wakeBusy = false; }
    if (!wakeHit && gen === wakeGen && wakeEnabled()) {
 // Permission/no-device errors back off to 30s instead of
 // re-asking for the mic every 250ms forever.
      const backoff = wakeFailures ? Math.min(30000, 2000 * wakeFailures) : 0;
      scheduleWake(Math.max(batterySaver ? 3500 : 250, backoff));
    }
  }
  function startWakeIfEnabled() {
    renderWake();
 if (!wakeEnabled()) { stopWake(); return; } // manual: mic fully off
    if (state.recording || speaking || state.busy || micTesting) {
      releaseWakeMic();
 scheduleWake(3000); // resume when manual voice/work ends
      return;
    }
    if (wakeBusy) { scheduleWake(300); return; }
 if (wakeTimer) { clearTimeout(wakeTimer); wakeTimer = null; } // explicit start beats a deferral
    wakeLoop();
  }

 // ---------- touchpad / mouse-wheel scroll ----------
 // Brain panel only scrolled by dragging its scrollbar;
 // two-finger touchpad did nothing. WebView2 precision-touchpad wheel
 // events can be lost over nested <details> cards, and
 // overscroll-behavior:contain trapped chaining. Handle wheel
 // ourselves: nearest scrollable ancestor that can still move in the
 // delta direction wins, otherwise chain outward to the panel.
  function initWheelScroll() {
    function canScroll(el, dy, dx) {
      const st = getComputedStyle(el);
      const oy = st.overflowY, ox = st.overflowX;
      const y = (oy === "auto" || oy === "scroll") && el.scrollHeight > el.clientHeight + 1;
      const x = (ox === "auto" || ox === "scroll") && el.scrollWidth > el.clientWidth + 1;
      if (dy > 0 && y && el.scrollTop + el.clientHeight < el.scrollHeight - 1) return true;
      if (dy < 0 && y && el.scrollTop > 0) return true;
      if (dx !== 0 && x) return true;
      return false;
    }
    document.addEventListener("wheel", (ev) => {
 if (ev.ctrlKey || ev.metaKey) return; // zoom gesture: leave alone
      if (ev.target.closest && ev.target.closest("select, textarea")) return;
      let dy = ev.deltaY, dx = ev.deltaX;
 if (ev.deltaMode === 1) { dy *= 33; dx *= 33; } // lines
 else if (ev.deltaMode === 2) { dy *= innerHeight; dx *= innerWidth; } // pages
      if (!dy && !dx) return;
      let el = ev.target instanceof Element ? ev.target : null;
      while (el && el !== document.body) {
        if (canScroll(el, dy, dx)) {
          ev.preventDefault();
          el.scrollBy({ top: dy, left: dx, behavior: "auto" });
          return;
        }
        el = el.parentElement;
      }
 // No scrollable ancestor under cursor (e.g. over composer/sidebar
 // while a panel is open): scroll the open panel / chat instead.
      const panel = document.querySelector(
        "#brainPanelBox[open], #settingsBox[open], #updatesPanelBox[open], .chat-stream, .expanded");
      if (panel && canScroll(panel, dy, dx)) {
        ev.preventDefault();
        panel.scrollBy({ top: dy, left: dx, behavior: "auto" });
      }
    }, { passive: false });
  }

 // ---------- drag by the explicit grip handle / header / orb ----------
 // only these handles start a drag (buttons never do), pointer
 // capture keeps it tracking outside the pill, and deltas are scaled by
 // devicePixelRatio because Go moves the window in physical px — at
 // 125/150% unscaled deltas made the window lag the cursor.

  function initDrag() {
    const pill = $("pill");
    let dragging = false, moved = false;
    let startX = 0, startY = 0, lastX = 0, lastY = 0;
    let pendingDx = 0, pendingDy = 0, flushTimer = null;

    function flush(end) {
      if (flushTimer) { clearTimeout(flushTimer); flushTimer = null; }
      if (pendingDx || pendingDy || end) {
        uiPost("/api/ui/move", { dx: pendingDx, dy: pendingDy, end: !!end });
        pendingDx = 0;
        pendingDy = 0;
      }
    }
    pill.addEventListener("pointerdown", (ev) => {
      if (ev.button !== 0 || ev.isPrimary === false) return;
      if (ev.target.closest("#waveform, button:not(#orbButton), input, select, a")) return;
      const handle = ev.target.closest("#dragHandle, #pillMain, #orbButton");
      if (!handle) return;
      dragging = true;
      moved = false;
      startX = lastX = ev.screenX;
      startY = lastY = ev.screenY;
 // NO capture yet — immediate capture retargeted click
 // away from orb/waveform. Capture only after real movement.
    });
    pill.addEventListener("pointermove", (ev) => {
      if (!dragging) return;
      const dpr = window.devicePixelRatio || 1;
      pendingDx += Math.round((ev.screenX - lastX) * dpr);
      pendingDy += Math.round((ev.screenY - lastY) * dpr);
      lastX = ev.screenX;
      lastY = ev.screenY;
      if (!moved && Math.abs(ev.screenX - startX) + Math.abs(ev.screenY - startY) > 5) {
        moved = true;
        try { pill.setPointerCapture(ev.pointerId); } catch (e) {}
      }
      if (moved && !flushTimer) flushTimer = setTimeout(() => flush(false), 60);
    });
    function endDrag(ev) {
      if (!dragging) return;
      dragging = false;
      try { if (ev && pill.hasPointerCapture(ev.pointerId)) pill.releasePointerCapture(ev.pointerId); } catch (e) {}
      if (moved) {
        flush(true);
 suppressClickUntil = Date.now() + 250; // drag must not trigger orb tap
      } else {
        pendingDx = 0;
        pendingDy = 0;
      }
    }
    pill.addEventListener("pointerup", endDrag);
    pill.addEventListener("pointercancel", endDrag);
  }

 // ---------- cursor-following light (subtle) ----------

  function initCursorLight() {
    let pending = false;
    let lastLightAt = 0;
    window.addEventListener("pointermove", (ev) => {
      const now = Date.now();
      if (pending || document.hidden || state.mode === "orb" || reducedMotion() ||
 now - lastLightAt < 50 || // throttle cursor light to ~20fps
          document.documentElement.dataset.theme !== "glass") return;
      lastLightAt = now;
      pending = true;
      requestAnimationFrame(() => {
        const rect = $("shell").getBoundingClientRect();
        document.documentElement.style.setProperty("--mx", (ev.clientX - rect.left) + "px");
        document.documentElement.style.setProperty("--my", (ev.clientY - rect.top) + "px");
        document.documentElement.style.setProperty("--orb-x", Math.max(-2,Math.min(2,(ev.clientX-rect.left)/Math.max(rect.width,1)*4-2))+"px");
        document.documentElement.style.setProperty("--orb-y", Math.max(-2,Math.min(2,(ev.clientY-rect.top)/Math.max(rect.height,1)*4-2))+"px");
        pending = false;
      });
    }, { passive: true });
  }

 // ---------- wiring ----------

 // keyboard icon: opens ONLY the Ask Orbital text box in front
 // of the pill — nothing else opens until the expand icon beside the
 // keyboard is clicked (full panel). Clicking keyboard again closes
 // the Ask box back to the plain pill bar.
  function toggleTextRow(show) {
    if (show === false) return;
    if (state.mode === "expanded" || state.mode === "big") { $("chatInput").focus(); return; }
    if (state.mode === "ask") { setMode("pill"); return; }
    setMode("ask");
    $("chatInput").focus();
  }
 // Voice-heard path: show transcript in the Ask box only, never
 // force the full panel open.
  function showAskBox() {
    if (state.mode === "pill" || state.mode === "orb") setMode("ask");
    else $("chatForm").classList.remove("hidden"); // expanded/big composer stays
  }

 // Chat history minimize/extend: "-" hides the history area (Ask box
 // and buttons remain, space freed), the square shows it again.
 // Persisted in localStorage; storage failure never breaks the UI.
  const CHAT_HISTORY_KEY = "orbital.chatHistoryHidden";
  function renderChatHistory() {
    const hidden = !!state.chatHistoryHidden;
    $("chatStream").classList.toggle("hidden", hidden);
    const btn = $("btnChatHistoryToggle");
    btn.textContent = hidden ? "\u25a1" : "\u2212"; // square / minus
    btn.setAttribute("aria-expanded", hidden ? "false" : "true");
    const label = t(hidden ? "chat_history_show" : "chat_history_hide");
    btn.setAttribute("aria-label", label);
    btn.title = label;
    const clearBtn = $("btnChatHistoryClear");
    if (clearBtn) {
      clearBtn.setAttribute("aria-label", t("chat_history_clear"));
      clearBtn.title = t("chat_history_clear");
    }
  }
 // Small delete beside -/square (user: chuto kore, no jam):
 // confirm, then clear UI bubbles AND stored history on the
 // backend (engine memory + undelivered replies). v7.23: pending
 // Muse ids are marked cleared so the ONE queue line never
 // resurrects for them via uiSync; new commands show again, and a
 // late reply still appends as a normal bubble.
  async function clearChatHistory() {
    if (!await confirmDialog({ message: t("chat_history_clear_confirm"), tier: 3,
      consequence: t("confirm_history_consequence"), reversible: false })) return;
    try { await api("/api/chat/clear", "POST", {}); } catch (e) { /* still clear UI */ }
    $("chatStream").replaceChildren();
    storedRecents = [];
    clearTaskState();
    renderRecents();
    Object.keys(museWaiting).forEach((id) => {
      if (typeof queueClearedIds !== "undefined") queueClearedIds[id] = true;
      delete museWaiting[id];
    });
    if (typeof renderQueueStatus === "function") renderQueueStatus();
    setInterim("");
    showToast(t("chat_history_cleared"));
  }
  function setChatHistoryHidden(hidden) {
    state.chatHistoryHidden = !!hidden;
    try { localStorage.setItem(CHAT_HISTORY_KEY, hidden ? "1" : "0"); } catch (e) {}
    renderChatHistory();
  }
 // Recent text persistence: restore stored chat on load;
 // survives restart/update. New chat clears only the view.
  let storedRecents = [];
  async function restoreChatHistory() {
    try {
      const data = await api("/api/chat/history", "GET", null, timeoutSignal(4000));
      const msgs = (data && data.messages) || [];
      storedRecents = msgs.filter((m) => m.who === "user").map((m) => m.text);
      if ($("chatStream").children.length === 0) {
        msgs.slice(-60).forEach((m) => {
          const d = appendMessage(m.text, m.who === "user" ? "user" : "orbital");
          renderReplyFiles(d, m.files);
        });
      }
      renderRecents();
    } catch (e) { /* history is best-effort */ }
  }

  function loadChatHistoryHidden() {
    try { state.chatHistoryHidden = localStorage.getItem(CHAT_HISTORY_KEY) === "1"; }
    catch (e) { state.chatHistoryHidden = false; }
    renderChatHistory();
  }

 // Ctrl+K palette: every action by name, filter + arrows/Enter/click.
  let paletteIndex = 0;
  let paletteReturnFocus = null;
  function paletteActions() {
    const guide = (state.config.controlMode ||
      (state.config.guideMode ? "guide" : "do")) === "guide";
    const actions = [
      ["nav_chat", () => $("navChat").click()],
      ["text_toggle_aria", () => toggleTextRow()],
      ["attach_aria", () => { toggleTextRow(); $("btnAttach").click(); }],
      ["btn_voice", onVoiceButton],
      ["btn_live_voice", onLiveVoiceButton],
      ["connect_title", onConnectButton],
      ["brain_title", () => openBrainPanel()],
      ["ai_title", () => openBrainSection("ai", "aiBox")],
      ["llm_title", () => openBrainSection("llm", "llmBox")],
      ["nav_learned", () => $("navLearned").click()],
      ["settings_title", () => openSettingsPanel()],
      ["updates_title", () => openUpdatesPanel("updatesBox")],
      ["check_update", () => { openUpdatesPanel("updatesBox"); checkUpdate(); }],
      ["brain_update_title", () => openUpdatesPanel("brainUpdateBox")],
      ["doctor", () => { openSettingsPanel("btnDoctor"); runDoctor(); }],
      ["undo_last", () => sendMetaCommand("undo")],
      ["replay_last", () => sendMetaCommand("replay")],
      [guide ? "do" : "guide", () => setGuideMode(!guide)],
      ["safe_mode", () => {
        const chk = $("chkSafeMode");
        chk.checked = !chk.checked;
        chk.dispatchEvent(new Event("change"));
      }],
      ["share_scope", () => {
        openSettingsPanel("selShareScope");
        const sel = $("selShareScope"); if (sel) sel.focus();
      }],
      ["language_label", () => setLanguage(state.lang === "bn" ? "en" : "bn")],
      ["theme_label", () => setTheme(state.theme === "glass" ? "normal" : "glass")],
      ["chat_history_clear", clearChatHistory],
      ["notify_aria", () => $("btnNotify").click()],
      [state.stopped ? "resume" : "btn_stop", onStopToggle],
      ["expand_aria", () => { if (state.mode === "big") setMode("pill"); else $("btnExpand").click(); }],
      ["orb_mode_aria", () => setMode("orb")],
      ["minimize_aria", () => $("btnBigMinimize").click()],
      ["maximize_aria", () => $("btnBigMaximize").click()],
      ["quit_btn", () => $("btnQuit").click()]
    ];
    if (state.recording || state.liveVoice) {
      actions.splice(6, 0,
        [state.muted ? "unmute_aria" : "mute_aria", () => setMuted(!state.muted)]);
    }
    return actions;
  }
  function renderPalette() {
    const q = ($("paletteInput").value || "").toLowerCase();
    const list = $("paletteList");
    list.replaceChildren();
    const matches = paletteActions().filter(([key]) =>
      !q || t(key).toLowerCase().indexOf(q) !== -1);
    if (!matches.length) {
      const empty = document.createElement("div");
      empty.className = "palette-empty";
      empty.textContent = t("palette_empty");
      list.appendChild(empty);
      $("paletteInput").removeAttribute("aria-activedescendant");
      return;
    }
    paletteIndex = Math.max(0, Math.min(paletteIndex, matches.length - 1));
    matches.forEach(([key, fn], i) => {
      const b = document.createElement("button");
      b.type = "button";
      b.id = "paletteItem" + i;
      b.className = "palette-item" + (i === paletteIndex ? " active" : "");
      b.setAttribute("role", "option");
      b.setAttribute("aria-selected", i === paletteIndex ? "true" : "false");
      b.textContent = t(key);
      b.addEventListener("mouseenter", () => {
        if (paletteIndex !== i) { paletteIndex = i; renderPalette(); }
      });
      b.addEventListener("click", () => { closePalette(); fn(); });
      list.appendChild(b);
    });
    $("paletteInput").setAttribute("aria-activedescendant",
      "paletteItem" + paletteIndex);
    const active = list.children[paletteIndex];
    if (active && active.scrollIntoView) {
      active.scrollIntoView({ block: "nearest" });
    }
  }
  function openPalette() {
    paletteReturnFocus = document.activeElement;
    if (state.mode !== "big" && state.mode !== "expanded") {
      setMode(state.platform === "windows" ? "big" : "expanded");
    }
    cancelPopExit($("palette"));
    $("palette").classList.remove("hidden");
    $("paletteInput").value = "";
    paletteIndex = 0;
    renderPalette();
    $("paletteInput").focus();
  }
  function closePalette() {
    popExit($("palette"));
    if (paletteReturnFocus && paletteReturnFocus.focus &&
        paletteReturnFocus.isConnected !== false) {
      try { paletteReturnFocus.focus(); } catch (e) {}
    }
    paletteReturnFocus = null;
  }
  function paletteOpen() {
    const p = $("palette");
    return !p.classList.contains("hidden") && !p.classList.contains("pop-out");
  }

  function wire() {
    initReducedMotion();
    initSegThumbs();
    const lens = $("privacyLens");
    if (lens) lens.addEventListener("click", () => {
 // Toggle: click expands Privacy Lens settings, click again
 // minimizes it back to chat (same control).
      const settings = $("settingsBox");
      if (settings && settings.open) {
        settings.open = false;
        lens.setAttribute("aria-expanded", "false");
        if (typeof renderNav === "function") renderNav();
        return;
      }
      openSettingsPanel("selShareScope");
      lens.setAttribute("aria-expanded", "true");
      const sel = $("selShareScope"); if (sel) sel.focus();
    });
 initSections(); // default collapsed, persisted choice
 initIdleShrink(); // idle pill -> tiny orb, hover expands
    loadChatHistoryHidden();
    restoreChatHistory();
    $("btnChatHistoryToggle").addEventListener("click", () =>
      setChatHistoryHidden(!state.chatHistoryHidden));
    $("btnChatHistoryClear").addEventListener("click", clearChatHistory);
    $("orbButton").addEventListener("click", onOrbTap);
    $("waveform").addEventListener("click", () => { if (Date.now() < suppressClickUntil) return; endVoiceSession(); });
    $("btnMicMute").addEventListener("click", () => setMuted(!state.muted));
    $("btnMic").addEventListener("click", onVoiceButton); // pill mic = voice mode
    $("btnTextToggle").addEventListener("click", () => toggleTextRow());
    $("btnExpand").addEventListener("click", () => {
 // Windows: expand = big chat window. Mac: expanded as before.
      if (state.platform === "windows") {
        setMode(state.mode === "big" ? "pill" : "big");
      } else {
        setMode(state.mode === "expanded" ? "pill" : "expanded");
      }
    });
 // big titlebar (Windows normal window): orb button ->
 // orb mode, - real minimize to taskbar, square maximize toggle,
 // X -> Allow/Cancel confirm -> full quit. Mac untouched: these
 // buttons only show in big (Windows-only mode).
    $("btnToOrb").addEventListener("click", () => setMode("orb"));
    $("btnBigMinimize").addEventListener("click", async () => {
      if (state.platform === "windows" && state.mode === "big") {
        await api("/api/ui/minimize", "POST", {}).catch(() => {});
      } else {
        setMode("pill");
      }
    });
    let maximizeBusy = false;
    $("btnBigMaximize").addEventListener("click", async () => {
      if (maximizeBusy) return;
      maximizeBusy = true; $("btnBigMaximize").disabled = true;
      try {
        const d = await api("/api/ui/maximize", "POST", {}).catch(() => null);
        if (d && d.ok && typeof d.maximized === "boolean") {
          state.maximized = d.maximized;
          renderMaximizeBtn();
        }
      } finally { maximizeBusy = false; $("btnBigMaximize").disabled = false; }
    });
    $("btnMinimize").addEventListener("click", () => {
 // Windows: X asks Allow/Cancel first. Mac: X fully quits
 // as before (user rule, unchanged).
      if (state.platform === "windows") { showCloseConfirm(); return; }
      api("/api/quit", "POST", {}).catch(() => {});
      showToast(t("quit_btn"));
    });
    $("btnCloseAllow").addEventListener("click", async () => {
      closeDialog($("closeConfirmDialog"));
      await api("/api/quit", "POST", {}).catch(() => {});
      showToast(t("quit_btn"));
    });
    $("btnCloseCancel").addEventListener("click", () =>
      closeDialog($("closeConfirmDialog")));
 // Sidebar hierarchy: primary / Brain group / Recents / profile.
    $("navChat").addEventListener("click", () => {
      closePanels();
      clearTaskState();
      $("chatStream").replaceChildren(); // view only: recents/history stay
      $("navSearch").value = "";
      renderRecents(); renderNav(); $("chatInput").focus();
    });
    $("navVoice").addEventListener("click", onVoiceButton);
    $("navLiveVoice").addEventListener("click", onLiveVoiceButton);
    $("navBrain").addEventListener("click", () => togglePanel("brainPanelBox"));
    $("navLearned").addEventListener("click", () => {
      openBrainPanel("brainBox");
      state.navPanel = "navLearned"; renderNav();
      if ($("learnedList").classList.contains("hidden")) $("btnLearned").click();
    });
    $("navSettings").addEventListener("click", () => togglePanel("settingsBox"));
    $("btnUpdateIcon").addEventListener("click", () => togglePanel("updatesPanelBox"));
    $("btnSettingsUpdate").addEventListener("click", () => openUpdatesPanel());
    $("btnThemeMode").addEventListener("click", () => {
      const order = ["dark", "light", "system"];
      const next = order[(order.indexOf(themeMode()) + 1) % 3];
      try { localStorage.setItem("orbital.themeMode", next); } catch (e) {}
      applyTheme(); showToast(t("theme_" + next), true);
    });
    const brainDisc = $("btnBrainDisconnect");
    if (brainDisc) brainDisc.addEventListener("click", disconnectConnect);
 // Search, suggestion chips, palette.
    $("navSearch").addEventListener("input", (ev) => {
      const q = (ev.target.value || "").toLowerCase();
      $("chatStream").querySelectorAll(".msg").forEach((m) => {
        m.style.display = !q || m.textContent.toLowerCase().indexOf(q) !== -1 ? "" : "none";
      });
      $("navRecentList").querySelectorAll(".nav-recent").forEach((m) => {
        m.style.display = !q || m.textContent.toLowerCase().indexOf(q) !== -1 ? "" : "none";
      });
    });
    document.querySelectorAll(".suggest-chip").forEach((b) => {
      b.addEventListener("click", () => {
        const key = b.getAttribute("data-chip");
        sendChat(key === "chip_numbers" ? "show numbers" : t(key),
          { displayText: t(key) });
      });
    });
    $("paletteInput").addEventListener("input", () => {
      paletteIndex = 0; renderPalette();
    });
    $("paletteInput").addEventListener("keydown", (ev) => {
      const items = $("paletteList").querySelectorAll(".palette-item");
      if (ev.key === "Enter") {
        ev.preventDefault();
        const item = items[paletteIndex] || items[0];
        if (item) item.click();
      } else if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
        ev.preventDefault();
        if (!items.length) return;
        paletteIndex = (paletteIndex +
          (ev.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
        renderPalette();
      }
    });
    document.addEventListener("keydown", (ev) => {
      if ((ev.ctrlKey || ev.metaKey) && (ev.key === "k" || ev.key === "K")) {
        ev.preventDefault();
        if (paletteOpen()) closePalette(); else openPalette();
      } else if (ev.key === "Escape" && paletteOpen()) {
        ev.preventDefault(); ev.stopImmediatePropagation();
        closePalette();
      }
    }, true);
    $("btnStopPill").addEventListener("click", onStopToggle);

    $("btnVoice").addEventListener("click", onVoiceButton);
    $("btnLiveVoice").addEventListener("click", onLiveVoiceButton);
    $("btnLiveVoicePill").addEventListener("click", onLiveVoiceButton);
    $("btnConnect").addEventListener("click", onConnectButton);
    $("btnStop").addEventListener("click", onStopToggle);

    $("btnGuide").addEventListener("click", () => setGuideMode(true));
    if ($("selControlMode")) $("selControlMode").addEventListener("change", (e) => {
      state.config.controlMode = e.target.value;
      state.config.guideMode = e.target.value === "guide";
      applyConfigToControls();
      saveConfig({ controlMode: e.target.value, guideMode: state.config.guideMode });
    });
    if ($("selSafetyLevel")) $("selSafetyLevel").addEventListener("change", (e) => saveConfig({ safetyLevel: e.target.value }));
    if ($("selShareScope")) $("selShareScope").addEventListener("change", async (e) => {
      const scope = e.target.value;
      state.config.shareScope = scope;
 applyConfigToControls(); // label/hint match the new scope at once
      renderPrivacyLens();
 // No shareArea in the patch: a custom area set before is
 // preserved, never reset to the center default here.
      const ok = await saveConfig({ shareScope: scope,
        shareWindow: ($("shareWindowName") || {}).value || "" });
      if (ok) showToast(t("share_saved", { n: t("share_" + scope) }), true);
    });
    if ($("shareWindowName")) $("shareWindowName").addEventListener("change", async (e) => {
      state.config.shareWindow = e.target.value;
      const ok = await saveConfig({ shareWindow: e.target.value });
      if (ok) showToast(t("share_saved", { n: t("share_window") }), true);
    });
    if ($("chkDualCheck")) $("chkDualCheck").addEventListener("change", (e) => saveConfig({ dualCheck: !!e.target.checked }));
    if ($("btnDoctor")) $("btnDoctor").addEventListener("click", runDoctor);
    if ($("btnUndoLast")) $("btnUndoLast").addEventListener("click", () => sendMetaCommand("undo"));
    if ($("btnReplayLast")) $("btnReplayLast").addEventListener("click", () => sendMetaCommand("replay"));
    $("btnDo").addEventListener("click", () => setGuideMode(false));

    const growComposer = () => {
      const ta = $("chatInput");
      ta.style.height = "auto";
      ta.style.height = Math.min(ta.scrollHeight, 160) + "px";
      ta.style.overflowY = ta.scrollHeight > 160 ? "auto" : "hidden";
    };
    $("chatInput").addEventListener("input", growComposer);
    $("chatInput").addEventListener("keydown", (ev) => {
      if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) {
        ev.preventDefault();
        $("chatForm").requestSubmit();
      }
    });

    $("btnAttach").addEventListener("click",()=>$("fileInput").click());
    $("fileInput").addEventListener("change",e=>{uploadFiles(e.target.files);e.target.value="";});
    document.addEventListener("dragover",e=>{e.preventDefault();document.body.classList.add("drag-over");});
    document.addEventListener("dragleave",()=>document.body.classList.remove("drag-over"));
    document.addEventListener("drop",e=>{e.preventDefault();document.body.classList.remove("drag-over");uploadFiles(e.dataTransfer.files);});
    document.addEventListener("paste",e=>{if(e.clipboardData&&e.clipboardData.files.length)uploadFiles(e.clipboardData.files);});
    $("chatForm").addEventListener("submit", (ev) => {
      ev.preventDefault();
      const input = $("chatInput");
      const text = input.value;
      input.value = "";
      input.style.height = "auto"; // shrink after send
 // Sending from Ask-only stays Ask-only (reply shows as pill
 // line); the full panel opens only via the expand icon.
      sendChat(text);
    });

    $("btnRetry").addEventListener("click", () => {
      const fn = retryFn;
      hideError();
      if (fn) fn();
    });
    $("btnErrorDismiss").addEventListener("click", () => {
 hideError(); // no auto-restart after error; tap Voice to retry
    });

    $("btnApprove").addEventListener("click", () => resolveApproval(true));
    $("btnDeny").addEventListener("click", () => resolveApproval(false));

    const btnRepair = $("btnVoiceRepair");
    if (btnRepair) btnRepair.addEventListener("click", async () => {
      state.pendingVoiceStart = false;
      setStatus("status_voice_downloading", "thinking");
      const r = await api("/api/voice/repair", "POST", {}).catch(() => ({}));
      if (r && r.voice) applyVoiceStatus(r.voice);
      pollVoiceUntilReady();
    });
    const btnVoiceDiag = $("btnVoiceDiag");
    if (btnVoiceDiag) btnVoiceDiag.addEventListener("click", async () => {
      const d = await api("/api/voice/diagnostics", "GET").catch(() => ({}));
      try { await navigator.clipboard.writeText(d.text || "no diagnostics"); showToast(t("connect_copied")); }
      catch (e) { showToast(d.text || ""); }
    });
    $("btnMicTest").addEventListener("click", runMicTest);
    let actionPadClicks = 0;
    $("actionTestPad").addEventListener("click", () => { actionPadClicks++; });
    $("btnActionTest").addEventListener("click", async () => {
      const pad = $("actionTestPad"), out = $("actionTestResult");
      pad.classList.remove("hidden"); // pad only while testing (minimal)
      await new Promise((res) => requestAnimationFrame(res));
      const r = pad.getBoundingClientRect(), dpr = window.devicePixelRatio || 1;
      const x = Math.round((window.screenX + r.left + r.width / 2) * dpr);
      const y = Math.round((window.screenY + r.top + r.height / 2) * dpr);
      const before = actionPadClicks;
      out.classList.remove("hidden"); out.textContent = "…";
      const data = await api("/api/action/selftest", "POST", { x: x, y: y }).catch(() => ({}));
      await new Promise((res) => setTimeout(res, 350));
      const padHit = actionPadClicks > before;
      pad.classList.add("hidden");
      out.textContent = (data && data.ok && padHit) ? t("action_test_done")
        : ((state.lang === "bn" && data && data.messageBn) ? data.messageBn : (data && data.message) || t("action_test_fail"));
    });
    $("btnVoiceDownloadCancel").addEventListener("click", async () => {
      voiceDownloadCancelledByUser = true;
      state.pendingVoiceStart = false;
      state.voiceSession = false;
      try { await api("/api/voice/download/cancel", "POST", {}); } catch (e) {}
      pollVoiceUntilReady();
    });

    $("chkLearning").addEventListener("change", async (ev) => {
      state.config.learningEnabled = ev.target.checked;
      await saveConfig({ learningEnabled: ev.target.checked });
    });
    async function renderLearned() {
      const box = $("learnedList");
      const d = await api("/api/learning", "GET").catch(() => null);
      const entries = (d && d.entries) || [];
      box.textContent = "";
      if (!entries.length) { box.textContent = t("learning_none"); return; }
      entries.slice(-20).reverse().forEach((e) => {
        const row = document.createElement("div"); row.className = "setting-row compact";
        const label = document.createElement("span");
        label.textContent = e.command + " → " + (e.correction || e.outcome);
        const del = document.createElement("button");
        del.type = "button"; del.className = "btn small secondary"; del.textContent = "×";
        del.setAttribute("aria-label", t("learning_delete"));
        del.addEventListener("click", async () => {
          await api("/api/learning/delete", "POST", { id: e.id }).catch(() => null);
          renderLearned();
        });
        row.appendChild(label); row.appendChild(del); box.appendChild(row);
      });
    }
    $("btnLearned").addEventListener("click", async () => {
      const box = $("learnedList");
      box.classList.toggle("hidden");
      if (!box.classList.contains("hidden")) renderLearned();
    });
    $("btnLearnedClear").addEventListener("click", async () => {
      await api("/api/learning/clear", "POST", {}).catch(() => null);
      showToast(t("learning_cleared")); renderLearned();
    });
 // opt-in learning share (Settings): consent default
 // OFF; queue visible/deletable; send only consented+connected.
    async function renderLearnShare() {
      const box = $("learnShareList");
      const d = await api("/api/learning/share", "GET").catch(() => null);
      const entries = (d && d.entries) || [];
      box.textContent = "";
      if (!entries.length) { box.textContent = t("learn_share_empty"); return; }
      entries.slice(-20).reverse().forEach((e) => {
        const row = document.createElement("div"); row.className = "setting-row compact";
        const label = document.createElement("span");
        label.textContent = e.instruction + " → " + (e.correction || e.outcome);
        const del = document.createElement("button");
        del.type = "button"; del.className = "btn small secondary"; del.textContent = "×";
        del.setAttribute("aria-label", t("learn_share_delete_one"));
        del.addEventListener("click", async () => {
          await api("/api/learning/share/delete", "POST", { id: e.id }).catch(() => null);
          renderLearnShare();
        });
        row.appendChild(label); row.appendChild(del); box.appendChild(row);
      });
    }
    async function finishPrivacy(on) {
      state.config.learningShareConsent = on;
      state.config.learningAgreementDone = true;
      $("chkLearningShare").checked = on;
      $("learnAgreeCard").classList.add("hidden");
      await saveConfig({ learningShareConsent: on, learningAgreementDone: true });
      if (!state.config.wakeConsent && !state.config.wakeAsked) {
        const card = $("wakeAskCard");
        if (card) card.classList.remove("hidden");
      }
    }
    $("btnLearnAgree").addEventListener("click", () => finishPrivacy(true));
    $("btnLearnDeny").addEventListener("click", () => finishPrivacy(false));
    $("btnPrivacyView").addEventListener("click", () => {
      openSettingsPanel("learningShareBox");
      const box = $("learningShareBox");
      if (box) { box.classList.add("privacy-highlight");
        setTimeout(() => box.classList.remove("privacy-highlight"), 2500); }
    });
 // update notification: bell + badge, click = info.
    const notifyState = { app: null, brain: null };
    function renderNotify() {
      const items = [];
      if (notifyState.app) items.push({ key: "notify_app", ver: notifyState.app, open: () => { openUpdatesPanel("updatesBox"); checkUpdate(); } });
      if (notifyState.brain) items.push({ key: "notify_brain", ver: notifyState.brain, open: () => openUpdatesPanel("brainUpdateBox") });
      const badge = $("notifyBadge");
      badge.textContent = items.length ? String(items.length) : "";
      badge.classList.toggle("hidden", !items.length);
      const ba = $("badgeAppUpdate");
      if (ba) { ba.textContent = items.length ? String(items.length) : "";
        ba.classList.toggle("hidden", !items.length); }
      const list = $("notifyList"); list.textContent = "";
      if (!items.length) {
        const d = document.createElement("div"); d.className = "notify-empty";
        d.textContent = t("notify_none"); list.appendChild(d); return;
      }
      items.forEach((it) => {
        const b = document.createElement("button"); b.type = "button";
        b.className = "notify-item";
        b.textContent = t(it.key) + (it.ver ? " · v" + it.ver : "");
        b.addEventListener("click", () => { popExit($("notifyCard")); it.open(); });
        list.appendChild(b);
      });
    }
    async function checkNotify() {
      try {
        const d = await api("/api/update/check", "POST", {});
        if (d && d.available) notifyState.app = scrub(d.latestVersion || d.version) || "";
        else if (d && d.state === "up_to_date") notifyState.app = null;
 // error/checking: keep the last known badge, never clear it
 // on a transient failure.
      } catch (e) {}
      try {
        const d = await api("/api/brains/update/check", "POST", {});
        const st = d && d.brainUpdate;
        if (st && st.available) notifyState.brain = scrub(st.latestVersion || st.version) || "";
        else if (st && st.state === "up_to_date") notifyState.brain = null; // error keeps badge
        if (st) showBrainUpdate(st);
      } catch (e) {}
      renderNotify();
    }
    $("btnNotify").addEventListener("click", () => {
      const card = $("notifyCard");
      if (card.classList.contains("hidden") || card.classList.contains("pop-out")) {
        cancelPopExit(card);
        card.classList.remove("hidden"); renderNotify();
      } else popExit(card);
    });
    document.addEventListener("click", (ev) => {
      if (!ev.target.closest("#notifyCard") && !ev.target.closest("#btnNotify") &&
          !$("notifyCard").classList.contains("hidden") &&
          !$("notifyCard").classList.contains("pop-out"))
        popExit($("notifyCard"));
    });
    state.notifyRefresh = checkNotify; state.notifyRender = renderNotify;
    setTimeout(checkNotify, 1500);
    setInterval(() => { if (!document.hidden) checkNotify(); }, 30 * 60 * 1000);
    $("chkLearningShare").addEventListener("change", async (ev) => {
      state.config.learningShareConsent = ev.target.checked;
      await saveConfig({ learningShareConsent: ev.target.checked });
      if (!ev.target.checked) showToast(t("learn_share_off"));
    });
    $("btnLearnShareView").addEventListener("click", async () => {
      const box = $("learnShareList");
      box.classList.toggle("hidden");
      if (!box.classList.contains("hidden")) renderLearnShare();
    });
    $("btnLearnShareClear").addEventListener("click", async () => {
      await api("/api/learning/share/clear", "POST", {}).catch(() => null);
      showToast(t("learning_cleared")); renderLearnShare();
    });
    $("btnConnectCopy").addEventListener("click", () => copyConnectDetails());
    $("btnMuseConfigure").addEventListener("click", configureMuse);
    $("btnConnectDiag").addEventListener("click", async () => {
      const d = await api("/api/connect/diagnostics", "GET").catch(() => null);
      if (!d || !d.ok) { showToast(t("error_generic")); return; }
      const text = "Orbital connect diagnostics v" + (d.version || "?") +
        "\nstate=" + (d.state || "?") + " stage=" + (d.stage || "?") +
        " errorCode=" + (d.errorCode || "-") + " attempt=" + (d.attempt || 0) +
        " protocol=" + (d.protocol || "-") + " provider=" + (d.provider || "-") +
        " relay=" + (d.relayState || "-") + "/" + (d.transport || "-") +
        " verified=" + !!d.verified + " enabled=" + !!d.museEnabled +
        "\n" + ((d.diagLog || []).join("\n"));
      try { await navigator.clipboard.writeText(text); showToast(t("connect_copied")); }
      catch (e) { showToast(scrub(text.slice(0, 200))); }
    });
    $("btnQuit").addEventListener("click", async () => {
      if (state.platform === "windows") { showCloseConfirm(); return; }
      await api("/api/quit", "POST", {}).catch(() => {});
      showToast(t("quit_btn"));
    });
    async function onVoiceMode(mode) {
      if (mode === "wake" && !state.config.wakeConsent) {
        if (!await confirmDialog({ message: t("wake_consent"), tier: 2,
          consequence: t("confirm_wake_consequence"), reversible: true })) { renderWake(); return; }
        state.config.wakeConsent = true;
        await saveConfig({ wakeConsent: true, wakeAsked: true });
      }
      state.config.voiceMode = mode;
      state.config.wakeWord = mode === "wake";
      state.config.wakeAsked = true;
      if (mode === "manual") stopWake(); // mic fully off NOW, before save
      await saveConfig({ voiceMode: mode, wakeWord: mode === "wake", wakeAsked: true });
      startWakeIfEnabled();
      renderWake();
      if (mode === "wake") showToast(t("wake_on_toast"));
    }
    const vmWake = $("voiceModeWake"), vmManual = $("voiceModeManual");
    if (vmWake) vmWake.addEventListener("change", () => { if (vmWake.checked) onVoiceMode("wake"); });
    if (vmManual) vmManual.addEventListener("change", () => { if (vmManual.checked) onVoiceMode("manual"); });
 // first-run wake consent card: clear ask once, never silent
 // always-on mic; after Yes, calling "Orbital" just works.
    const wakeAskYes = $("btnWakeAskYes"), wakeAskNo = $("btnWakeAskNo");
    if (wakeAskYes) wakeAskYes.addEventListener("click", async () => {
      $("wakeAskCard").classList.add("hidden");
      state.config.wakeConsent = true;
      state.config.wakeWord = true;
      state.config.wakeAsked = true;
      state.config.voiceMode = "wake";
      await saveConfig({ wakeConsent: true, wakeWord: true, wakeAsked: true, voiceMode: "wake" });
      renderWake();
      startWakeIfEnabled();
      showToast(t("wake_on_toast"));
    });
    if (wakeAskNo) wakeAskNo.addEventListener("click", async () => {
      $("wakeAskCard").classList.add("hidden");
 stopWake(); // declined: mic fully off
      state.config.wakeAsked = true;
      await saveConfig({ wakeAsked: true });
    });
    $("btnConnectDisconnect").addEventListener("click", disconnectConnect);
    $("btnConnectConsentYes").addEventListener("click", () => {
      closeDialog($("connectConsentDialog"));
      if (connectConsentResolver) connectConsentResolver(true);
      connectConsentResolver = null;
    });
    $("btnConnectConsentNo").addEventListener("click", () => {
      closeDialog($("connectConsentDialog"));
      if (connectConsentResolver) connectConsentResolver(false);
      connectConsentResolver = null;
    });
    $("connectConsentDialog").addEventListener("cancel", () => {
      if (connectConsentResolver) connectConsentResolver(false);
      connectConsentResolver = null;
    });

    $("setLangEn").addEventListener("click", () => setLanguage("en"));
    $("setLangBn").addEventListener("click", () => setLanguage("bn"));
    $("setThemeNormal").addEventListener("click", () => setTheme("normal"));
    $("setThemeGlass").addEventListener("click", () => setTheme("glass"));
    $("speedDeliberate").addEventListener("click", () => setActionSpeed("deliberate"));
    $("speedBalanced").addEventListener("click", () => setActionSpeed("balanced"));
    $("speedFast").addEventListener("click", () => setActionSpeed("fast"));

    $("customInstructions").addEventListener("input", (ev) => {
      state.config.customInstructions = ev.target.value;
      if (customInstructionsTimer) clearTimeout(customInstructionsTimer);
      customInstructionsTimer = setTimeout(() => saveConfig({ customInstructions: state.config.customInstructions || "" }), 800);
    });
    $("customInstructions").addEventListener("change", (ev) => {
      state.config.customInstructions = ev.target.value;
      saveConfig({ customInstructions: ev.target.value });
    });
    $("chkSafeMode").addEventListener("change", async (ev) => {
 // Dedicated patch: toggle applies at once and persists;
 // a full saveConfig() could race and revert it.
      state.config.safeMode = ev.target.checked;
      try {
        const data = await api("/api/config", "POST", { safeMode: ev.target.checked });
        if (data && data.config) mergeConfig(data.config);
      } catch (e) { showToast(t("error_generic")); }
      applyConfigToControls();
    });
    $("chkVoiceEnabled").addEventListener("change", (ev) => {
      state.config.voiceEnabled = ev.target.checked;
      saveConfig({ voiceEnabled: ev.target.checked });
    });
    $("chkLocalLlm").addEventListener("change", (ev) => {
      state.config.useLocalLlm = ev.target.checked;
      saveConfig({ useLocalLlm: ev.target.checked });
    });

    [["voiceLangAuto","auto"],["voiceLangEn","en"],["voiceLangBn","bn"]].forEach(([id, lang]) => {
      $(id).addEventListener("click", () => { state.voiceLang = lang; applyConfigToControls(); saveConfig({ voiceLang: lang }); });
    });
    $("btnBrainUpdate").addEventListener("click", brainUpdateOneClick);
    $("brainSelect").addEventListener("change", onBrainSelect);
 // Option labels are not rebuilt while the dropdown is focused;
 // rebuild on blur so a status change during focus is not stale.
    $("brainSelect").addEventListener("blur", () => renderBrainSelector());
 // Local LLM manager: status fetched only while the Brain panel
 // is open (or a download is running — scheduleLLMPoll enforces).
    $("settingsBox").addEventListener("toggle", () => {
      renderNav();
      if (llmPanelOpen()) refreshLLM();
      else scheduleLLMPoll();
    });
    $("updatesPanelBox").addEventListener("toggle", () => { renderNav(); });
    $("brainPanelBox").addEventListener("toggle", () => {
      renderNav();
      if ($("brainPanelBox").open) refreshProviderCredits();
      if (llmPanelOpen()) refreshLLM();
      else scheduleLLMPoll();
    });
    $("btnLlmDownloadCancel").addEventListener("click", llmCancelDownload);
    $("btnLlmAdd").addEventListener("click", llmAddOwn);
    $("llmAddPath").addEventListener("keydown", (ev) => {
      if (ev.key === "Enter" && !ev.isComposing) { ev.preventDefault(); llmAddOwn(); }
    });
    $("btnLlmGpu").addEventListener("click", llmGpuEngine);
    $("btnLlmUnload").addEventListener("click", llmUnload);
    $("btnBrainRollback").addEventListener("click", brainRollback);
 // Typing guard wired: native Esc-Esc ignores Esc while typing here.
    document.addEventListener("focusin", (ev) => {
      const t2 = ev.target;
      if (t2 && (t2.tagName === "INPUT" || t2.tagName === "TEXTAREA" || t2.isContentEditable)) {
        uiPost("/api/ui/typing", { typing: true });
      }
    });
    document.addEventListener("focusout", (ev) => {
      const n = ev.relatedTarget;
      const still = n && (n.tagName === "INPUT" || n.tagName === "TEXTAREA" || n.isContentEditable);
      if (!still) uiPost("/api/ui/typing", { typing: false });
    });
    document.addEventListener("visibilitychange", () => { refreshLiveStream(); });
 // outside-click collapse: focus loss (click outside Orbital)
 // collapses expanded/ask -> pill, unless recording/working/
 // approval/typing. v7.23 big NEVER collapses on outside click.
 // Native mouse hook does the same; guards sync to Go.
    const collapseGuards = () => {
      const ae = document.activeElement;
      const typing = !!(ae && (ae.tagName === "INPUT" || ae.tagName === "TEXTAREA" ||
        ae.tagName === "SELECT" || ae.isContentEditable));
      return { recording: !!state.recording,
        working: !!state.busy || state.connectState === "connecting" ||
          (state.connectState === "ready" && !state.connectCopied && !state.museConnected),
        approval: approvalQueue.length > 0 || !!approvalShowingId, typing: typing };
    };
    let lastGuardSig = "";
    const syncCollapseGuards = () => { const g = collapseGuards(); const sig = JSON.stringify(g);
      if (sig === lastGuardSig) return; lastGuardSig = sig; uiPost("/api/ui/guard", g); };
    setInterval(syncCollapseGuards, 3000);
    window.addEventListener("blur", () => {
      syncCollapseGuards();
      const g = collapseGuards();
      if ((state.mode === "expanded" || state.mode === "ask") && !g.recording && !g.working &&
          !g.approval && !g.typing) {
        setTimeout(() => { if (!document.hasFocus()) setMode("pill"); }, 120);
      }
    });
    const macRecheck = $("btnMacPermRecheck");
    if (macRecheck) macRecheck.addEventListener("click", () => refreshMacPermissions(true));
    $("btnCheckUpdate").addEventListener("click", checkUpdate);
    $("btnApplyUpdate").addEventListener("click", applyUpdate);
    $("btnLaterUpdate").addEventListener("click", () => {
      $("btnApplyUpdate").classList.add("hidden");
      $("btnLaterUpdate").classList.add("hidden");
      setUpdateMessage(() => t("update_idle"));
    });
    $("btnCancelUpdate").addEventListener("click", async () => {
      const d = await api("/api/update/cancel", "POST", {}).catch(() => null);
      if (d) setUpdateMessage(() => pickMsg(d) || t("update_idle"));
      $("btnCancelUpdate").classList.add("hidden");
    });

 // Approval keyboard: Esc = Deny. Enter = Allow only when the
 // confirmation card itself has focus and the item is tier 1/2;
 // tier 3 is click-only, so Enter/Space on the focused Allow
 // button must not activate it either.
    document.addEventListener("keydown", (ev) => {
      if (!approvalShowingId) return;
      const card = $("approvalCard");
      if (ev.key === "Escape") {
        ev.preventDefault(); ev.stopPropagation();
        resolveApproval(false);
      } else if ((ev.key === "Enter" || ev.key === " ") &&
          card && card.contains(document.activeElement)) {
        const tier = approvalTier(approvalQueue[0]);
        if (tier >= 3) {
 ev.preventDefault(); ev.stopPropagation(); // click only
        } else if (ev.key === "Enter") {
          ev.preventDefault(); ev.stopPropagation();
          resolveApproval(true);
        }
 // tier 1/2 Space keeps native button behaviour.
      }
    }, true);

 // Esc twice within 1s (not while typing) stops everything.
 // Ctrl+Shift+Space is handled natively; ignored here.
    document.addEventListener("keydown", (ev) => {
      if (ev.key !== "Escape" || ev.repeat) return; // ignore key-repeat
      const target = ev.target;
      const typing = target && (target.tagName === "INPUT" ||
        target.tagName === "TEXTAREA" || target.tagName === "SELECT" ||
        target.isContentEditable);
      if (typing) return;
      const now = Date.now();
      if (now - lastEscAt <= 1000) {
        lastEscAt = 0;
        onStop();
      } else {
        lastEscAt = now;
      }
    });
  }

 // Native Esc-Esc / tray stop reaches the browser via stopSeq polling:
 // mic tracks are stopped, voice session ends, speech is cut.
  function hardStopLocal() {
    stopLiveVoice(false, true);
    voiceGen++; speakGen++; transcribeGen++;
    state.stopped = true;
 stopWake(); // native Stop = wake mic fully off
    renderStopToggle();
    clearApprovalQueue();
    state.voiceSession = false;
    state.voicePaused = true;
    state.pendingVoiceStart = false;
    stopVoicePolling();
 // Pause does not disconnect Muse: keep connect state/polling.
    connectRenderSig = ""; renderConnectState();
    if (state.live) { setLiveStream(false); state.live = false; renderLiveState(); }
 cancelRecording(); // teardownMic stops every track
    renderVoiceState();
    if (speakAudio) { try { speakAudio.pause(); } catch (e) {} speakAudio = null; }
    if (speakFinish) speakFinish();
    speaking = false;
    state.busy = false;
    if (state.live) setLiveStream(false);
    setInterim("");
    setStatus("status_stopped", "paused");
    renderStatus();
  }

 // Poll native pill state: Ctrl+Shift+Space/tray resize the window in Go;
 // the inner UI follows the same state so they can never be inverse (#2).
  function startUiSync() {
    if (uiSyncTimer) return;
    const tick = async () => {
 // Adaptive coalesced polling: 2s surfaced, 5s orb, paused hidden.
      uiSyncTimer = setTimeout(tick, document.hidden ? 30000 : (Object.keys(museWaiting).length || state.busy) ? 400 : state.mode === "orb" ? 15000 : 3000); // fast while waiting for Muse reply
 if (!state.csrf || uiSyncInflight) return; // hidden: slow 30s poll still catches Alt+F4/tray
      uiSyncInflight = true;
      try {
        const data = await api("/api/ui/state", "GET", null, timeoutSignal(4000));
        if (typeof data.stopSeq === "number") {
          if (seenStopSeq === null) seenStopSeq = data.stopSeq;
          else if (data.stopSeq !== seenStopSeq) {
            seenStopSeq = data.stopSeq;
            hardStopLocal();
          }
        }
        if (typeof data.stopped === "boolean" && data.stopped !== state.stopped) {
 if (data.stopped) hardStopLocal(); // Paused everywhere, consistent
          else {
            state.stopped = false;
            state.voicePaused = false;
            renderStopToggle();
          }
        }
        if (typeof data.maximized === "boolean" &&
            data.maximized !== state.maximized) {
          state.maximized = data.maximized;
          renderMaximizeBtn();
        }
        if (typeof data.closeRequestSeq === "number") {
          if (seenCloseSeq === null) seenCloseSeq = data.closeRequestSeq;
          else if (data.closeRequestSeq !== seenCloseSeq) {
            seenCloseSeq = data.closeRequestSeq;
 showCloseConfirm(); // Alt+F4 gated natively
          }
        }
        if (typeof data.settingsSeq === "number") {
          if (state.seenSettingsSeq == null) state.seenSettingsSeq = data.settingsSeq;
          else if (data.settingsSeq !== state.seenSettingsSeq) {
            state.seenSettingsSeq = data.settingsSeq;
            openSettingsPanel();
          }
        }
        if (typeof data.safeMode === "boolean" && data.safeMode !== state.config.safeMode) {
          state.config.safeMode = data.safeMode;
          applyConfigToControls();
        }
        if (Array.isArray(data.approvals)) {
 data.approvals.forEach((item) => queueApproval(item)); // folded into uiSync
        }
        if (data.connect) applyConnectStatus(data.connect);
        if (Array.isArray(data.musePending)) {
 // ONE queue line: rebuild pending set from server
 // (count+state+age), auto-clear when empty, no bubbles.
          const seen = {};
          data.musePending.forEach((p) => {
            if (!p || !p.id) return;
            seen[p.id] = true;
            const prev = museWaiting[p.id];
            museWaiting[p.id] = {
              state: p.state || "waiting",
              ageSec: typeof p.ageSec === "number" ? p.ageSec : (prev ? prev.ageSec : 0),
              seenAt: Date.now()
            };
          });
          Object.keys(museWaiting).forEach((id) => {
            if (!seen[id]) { delete museWaiting[id]; delete queueClearedIds[id]; }
          });
          renderQueueStatus();
        }
        if (Array.isArray(data.museReplies)) {
          data.museReplies.forEach((r) => {
            if (!r || (!r.text && !(r.files && r.files.length))) return;
            if (r.commandId) {
              delete museWaiting[r.commandId];
              delete queueClearedIds[r.commandId];
              renderQueueStatus();
            }
            const replyDiv = appendMessage("", "orbital");
            streamReveal(replyDiv, r.text || "");
            renderReplyFiles(replyDiv, r.files);
            if (r.commandId && r.commandId === liveWaitingMuseId) {
              liveWaitingMuseId = "";
            }
            if (r.speak && state.liveVoice) {
 // Muse reply spoken in the call — unless the user already
 // barged in with a newer command (superseded: shown only).
              if (r.commandId && liveSupersededMuse.has(r.commandId)) {
                liveSupersededMuse.delete(r.commandId);
              } else if (!state.busy && !liveMic.speechSeen &&
                  (state.livePhase === "waiting" || state.livePhase === "listening")) {
                liveQueuedSentences = new Set();
                splitSentences(r.text, true).sentences
                  .forEach((sent) => liveEnqueueSpeak(sent));
                liveSpeakDrain().then(() => {
                  if (state.liveVoice && !state.busy) liveEnterListening();
                });
              } else {
 livePendingMuseSpeak = r.text; // after the current turn
              }
            } else if (r.speak) speak(r.text);
          });
        }
        if (Date.now() - lastLocalModeAt < 1500) return;
        let mode = data.mode;
        if (mode === "listening" || mode === "working") mode = "pill";
        if (mode && mode !== state.mode) setMode(mode, true);
      } catch (e) { /* server restarting; keep polling */ }
      finally { uiSyncInflight = false; }
    };
    uiSyncTimer = setTimeout(tick, 2000);
  }

 // ---------- Mac permissions (Settings only, no nagging) ----------
  async function refreshMacPermissions(force) {
    const box = $("macPermBox"), list = $("macPermList");
    if (!box || !list) return;
    const data = await api("/api/mac/permissions" + (force ? "?force=1" : ""), "GET", null, timeoutSignal(6000)).catch(() => null);
    const perms = data && data.permissions;
    if (!perms || perms.platform !== "darwin") { box.classList.add("hidden"); return; }
    box.classList.remove("hidden");
    if (perms.warning && !window.__macPermWarned) { window.__macPermWarned = true; showToast(perms.warning); }
    list.textContent = "";
    [["accessibility", "mac_perm_accessibility"], ["screen", "mac_perm_screen"],
     ["microphone", "mac_perm_microphone"], ["appleEvents", "mac_perm_apple_events"]
    ].forEach(([key, labelKey]) => {
      const label = t(labelKey);
      const row = document.createElement("div");
      row.className = "setting-row";
      const name = document.createElement("span");
      name.textContent = label + " — " + (perms[key] ? t("mac_perm_ok") : t("mac_perm_missing"));
      row.appendChild(name);
      if (!perms[key]) {
        const b = document.createElement("button");
        b.type = "button"; b.className = "btn small secondary";
        b.textContent = t("mac_perm_open");
        b.addEventListener("click", () =>
          api("/api/mac/permissions/open", "POST", { which: key }).catch(() => {}));
        row.appendChild(b);
      }
      list.appendChild(row);
    });
  }

 // ---------- boot ----------

  async function boot() {
 if (bootStarted) return; // idempotent
    bootStarted = true;
    orb = new window.OrbitalOrb($("orbCanvas"));
    wire();
 applyReducedMotion(); // freeze orb if reduced motion is on
    initWheelScroll();
    initDrag();
    initCursorLight();
    applyI18n();
    applyTheme();
    applyConfigToControls();
 // server pillMode decides (Windows big, Mac pill); no pill flash
    setStatus("status_loading", "thinking");
    try {
      let data=null,lastErr=null; for(let i=0;i<6;i++){try{data=await api("/api/bootstrap","GET",null,timeoutSignal(5000));break;}catch(e){lastErr=e;await new Promise(r=>setTimeout(r,700*(i+1)));}} if(!data) throw lastErr||new Error("bootstrap"); const bb=$("bootBanner"); if(bb){const wait=Math.max(0,650-performance.now()); setTimeout(()=>{bb.classList.add("boot-done"); setTimeout(()=>bb.remove(),300);},wait);}
      if (data.csrf) state.csrf = String(data.csrf);
      state.platform = data.platform || ""; // before pillMode (big gate)
      if (typeof data.stopSeq === "number") seenStopSeq = data.stopSeq;
      if (data.pillMode === "orb" || data.pillMode === "pill" ||
          data.pillMode === "ask" || data.pillMode === "expanded" ||
          data.pillMode === "big") {
        setMode(data.pillMode, true);
      } else {
        uiPost("/api/ui/state", { mode: state.mode });
      }
      startUiSync();
      if (data.version) $("versionTag").textContent = "v" + scrub(data.version);
      state.platform = data.platform || "";
      document.body.setAttribute("data-platform", state.platform);
      if (state.platform === "darwin") refreshMacPermissions();
      uiPost("/api/ui/ready", {}); // ui:ready handshake (watchdog)
      if (data.hotkeyError) showToast(scrub(data.hotkeyError));
      if (data.macTranslocated) showToast(t("mac_translocated"));
      if (data.updateNote && String(data.updateNote).indexOf("failed:") === 0) {
        appendMessage(scrub(String(data.updateNote).split(":").slice(2).join(":")), "orbital");
      }
      if (data.updateNote === "available") showToast(t("update_available", { version: "" }));
      mergeConfig(data.config);
      applyI18n();
      applyTheme();
      applyConfigToControls();
      if (data.voice) applyVoiceStatus(data.voice);
      if (data.connect) applyConnectStatus(data.connect);
      if (data.aiProviders) { state.aiProviders = data.aiProviders; renderAIProviders(); }
      if (data.brainSelector) { state.brainSelector = data.brainSelector; renderBrainSelector(); }
      if (data.brainUpdate) showBrainUpdate(data.brainUpdate);
      if (data.stopped) {
        state.stopped = true;
 state.voicePaused = true; // Paused from boot, not Ready
        renderStopToggle();
      }
      if (typeof data.maximized === "boolean") {
        state.maximized = data.maximized; renderMaximizeBtn();
      }
      if (typeof data.closeRequestSeq === "number") {
        seenCloseSeq = data.closeRequestSeq;
      }
      if (data.liveVoice) {
 // Fresh page: mic is not open, never fake a live call.
        api("/api/voice/live", "POST", { on: false }).catch(() => {});
      }
      const liveOn = data.live === true ||
        (data.live && (data.live.on || data.live.active || data.live.state === "on"));
 state.live = false; // Live option removed
      setStatus(state.stopped ? "status_stopped" : "status_ready",
        state.stopped ? "paused" : "idle");
 // Pending approvals: FIFO queue (uiSync keeps it fresh).
      if (Array.isArray(data.approvals)) {
        data.approvals.forEach((item) => queueApproval(item));
      }
      startWakeIfEnabled();
      if (!state.config.learningAgreementDone) {
 // First-run agreement: short line, toggle default ON,
 // user may switch OFF then Agree. Nothing collected or
 // sent before Agree.
        const card = $("learnAgreeCard");
        if (card) { card.classList.remove("hidden"); setMode(state.platform === "windows" ? "big" : "expanded"); }
      } else if (!state.config.wakeConsent && !state.config.wakeAsked) {
        const card = $("wakeAskCard");
        if (card) { card.classList.remove("hidden"); setMode(state.platform === "windows" ? "big" : "expanded"); }
      }
    } catch (e) {
      setStatus("status_error", "paused");
      showError("error_generic", () => { bootStarted = false; boot(); });
    }
  }

  window.addEventListener("error",()=>{const bb=$("bootBanner"); if(bb && !bb.classList.contains("boot-done")){bb.innerHTML=""; bb.textContent=t("boot_error");}}); if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }
})();
