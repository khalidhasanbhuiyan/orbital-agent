package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"orbital-agent/internal/aiconnect"
	"orbital-agent/internal/brain"
	"orbital-agent/internal/brainpkg"
	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
	"orbital-agent/internal/learning"
	"orbital-agent/internal/llm"
	"orbital-agent/internal/muse"
	"orbital-agent/internal/relay"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
	"orbital-agent/internal/tunnel"
	"orbital-agent/internal/ui"
	"orbital-agent/internal/updater"
	"orbital-agent/internal/voice"
	"orbital-agent/internal/wake"
	"orbital-agent/internal/web"
	"orbital-agent/internal/whisper"
)

type app struct {
	store         *config.Store
	eng           *brain.Engine
	sessions      *security.Sessions
	approvals     *security.Approvals
	whisper       *whisper.Manager
	tunnel        *tunnel.Manager
	relay         *relay.Client
	mcpSrv        *muse.Server
	ai            *aiconnect.Manager
	brains        *brainpkg.Manager
	port          int
	liveVoiceOn   atomic.Bool // Live Voice call session (mic owned by UI)
	stopSeq       atomic.Int64
	settingsSeq   atomic.Int64 // bumped on every stopAll; web UI polls it to kill the mic
	perfLabel     string
	uiMgr         *ui.Manager
	activeUntil   atomic.Int64                                                                    // unix nano: recent interaction => 10fps feed
	uiSeen        atomic.Bool                                                                     // heartbeat: UI page actually loaded
	executor      func(action, target string, run func() system.ActionResult) system.ActionResult // injectable for tests
	gateOnce      sync.Once
	gateInst      *system.ActionGate // FIFO action gate (dispatch/fast/MCP)
	pingMu        sync.Mutex
	pingHits      map[string][]time.Time
	creds         credstore.Store
	quitting      atomic.Bool
	instanceTok   string
	headless      bool
	reloadMu      sync.Mutex
	reloadWin     func()
	updateNote    atomic.Value // string: auto-check result for bootstrap
	learn         *learning.Store
	learnShare    *learning.ShareStore
	learnSyncURL  func() string // test seam; nil = relay /learning
	learnHTTP     *http.Client  // test seam; nil = default
	learnMu       sync.Mutex    // share-store create + enqueue/purge seam
	learnKick     chan struct{}
	learnSyncOnce sync.Once
	lastCommandMu sync.Mutex
	lastCommand   string
	// Wait/Continue pause + undo/replay journal (per app, pinned brain)
	metaMu        sync.Mutex
	journalText   string
	journalSteps  []brain.PlanStep
	journalBrain  string
	pausedLatch   bool
	pausedAt      time.Time
	pauseWindow   string
	pauseScreenW  int
	pauseScreenH  int
	replayRunning bool
	engStopHeld   bool
	// In-flight chat/stream turns + CLI children, cancelled by
	// Wait / brain switch / Stop so old work never executes late.
	inflightMu      sync.Mutex
	inflight        map[uint64]context.CancelFunc
	inflightSeq     uint64
	cliMu           sync.Mutex
	cliCancels      map[uint64]context.CancelFunc
	cliSeq          uint64
	brainEpoch      atomic.Uint64 // bumped on every brain switch
	connectMu       sync.Mutex
	tokenMu         sync.Mutex
	tokenCache      string
	brainMu         sync.Mutex
	brainKey        string
	brainCached     any
	wake            *wake.Machine
	museMu          sync.Mutex
	museQueue       []museQueuedCommand // persistent, unanswered Muse commands
	museQueueNotify chan struct{}       // closed+replaced on queue, wakes waiters
	museQueueLoaded bool
	museQueuePath   string       // tests override; default config dir
	museReplies     []museReply  // Muse answers shown as Orbital
	museLastCall    atomic.Int64 // unix nano of last authenticated MCP call
	// token generation of that last real Muse call.
	// Connected only when it equals the current tokenGen; cleared
	// (sentinel) on rotate/disconnect/stop so a stale pairing can
	// never keep showing Connected / hiding the connect strip.
	museConnectedGen atomic.Uint64
	// connect honesty: transport-ready is not Ready until an
	// external desktop_ping + desktop_observe through the public
	// endpoint verifies (see verifyBridge). Cache is per
	// endpoint+token generation; verifyGen invalidates in-flight
	// results on disconnect/stop/token rotation.
	tokenGen        atomic.Uint64 // bumped on every pairing-token rotation
	connectGen      atomic.Uint64 // bumped per fresh Connect attempt/disconnect/stop
	connectConsent  atomic.Bool
	pairingFresh    atomic.Bool // Connect pressed this run: first token mint allowed   // download consent of the current attempt
	relaySkip       atomic.Bool
	relayVerifySkip atomic.Bool // relay already failed this attempt: tunnel phase, keep URL for next Connect
	verifyMu        sync.Mutex
	verifyKey       string         // endpoint + token generation
	verifyState     string         // verifying|verified|failed|degraded (for verifyKey)
	verifyAt        time.Time      // when verifyState was reached (TTL re-verify)
	verifyDiag      map[string]any // sub-stage diagnostics, no endpoint/token
	verifyGen       uint64
	museCallMu      sync.Mutex // held during self-verify MCP calls so OnCall cannot mark Muse connected
	// bridgeEndpointFn is a test seam for a fake public endpoint;
	// nil in production (relay endpoint / tunnel PublicURL used).
	bridgeEndpointFn func() (endpoint, provider string, ready bool)
	llmMu            sync.Mutex
	llmMgr           *llm.Manager // Local LLM (GGUF) brain
	ramTotalMB       uint64
}

// actionGate is the shared FIFO gate for every mutating surface.
func (a *app) actionGate() *system.ActionGate {
	a.gateOnce.Do(func() { a.gateInst = system.DefaultActionGate() })
	return a.gateInst
}

// dispatch runs one action through the FIFO action gate and the
// executor, and logs the outcome to action.log (redacted) so
// failures are diagnosable after the fact. A Stop bump while queued
// aborts the action before it runs.
func (a *app) dispatch(action, target string, run func() system.ActionResult) system.ActionResult {
	return a.dispatchPaused(action, target, run, false)
}

// dispatchAllowPaused is only for the explicit user Undo meta
// command, which stays available while paused.
func (a *app) dispatchAllowPaused(action, target string, run func() system.ActionResult) system.ActionResult {
	return a.dispatchPaused(action, target, run, true)
}

func (a *app) dispatchPaused(action, target string, run func() system.ActionResult, allowPaused bool) system.ActionResult {
	if !allowPaused && a.isPaused() {
		return system.ActionResult{OK: false, Action: action, Outcome: system.OutcomeFailed,
			Message: "Paused by user: action not executed. Say continue first.", MessageBN: "থামানো আছে: কাজ করা হয়নি। আগে চালিয়ে যাও বলুন।"}
	}
	gr := a.actionGate().Acquire("")
	if gr.Aborted || gr.Lease == nil {
		return system.ActionResult{OK: false, Action: action, Outcome: system.OutcomeFailed,
			Message: "Stopped by user: action not executed.", MessageBN: "থামানো আছে: কাজ করা হয়নি।"}
	}
	defer gr.Lease.Release()
	if !allowPaused && a.isPaused() { // Wait landed while queued on the gate
		return system.ActionResult{OK: false, Action: action, Outcome: system.OutcomeFailed,
			Message: "Paused by user: action not executed. Say continue first.", MessageBN: "থামানো আছে: কাজ করা হয়নি। আগে চালিয়ে যাও বলুন।"}
	}
	system.ClearAgentCursor() // explicit action: never takeover false-positive
	var res system.ActionResult
	if a.executor != nil {
		res = a.executor(action, target, run)
	} else {
		res = run()
	}
	if res.Action == "" {
		res.Action = action
	}
	res = res.FinalizeOutcome()
	if res.ID == 0 {
		res.ID = gr.Lease.ID()
	}
	logPath := filepath.Join(config.ConfigDir(), "action.log")
	if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(lf, "%s action=%s target=%q ok=%v msg=%q\n",
			time.Now().Format(time.RFC3339), action, redactCLIText(target), res.OK, redactCLIText(res.Message))
		_ = lf.Close()
	}
	return res
}

func (a *app) markActive() { a.activeUntil.Store(time.Now().Add(20 * time.Second).UnixNano()) }

// showDialog: native dialog in the selected UI language only
// (English default, Bangla when selected — v5.4).
func showDialog(enTitle, enMsg, bnTitle, bnMsg string) {
	if config.SavedLanguage() == "bn" {
		system.ShowErrorDialog(bnTitle, bnMsg)
		return
	}
	system.ShowErrorDialog(enTitle, enMsg)
}

func main() {
	// RAM: soft heap cap + tighter GC (user env wins).
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(256 << 20)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}
	// GUI exe has no console: every startup failure must land in a log
	// file AND a visible Bangla dialog, never silent.
	logPath := filepath.Join(config.ConfigDir(), "startup.log")
	_ = os.MkdirAll(config.ConfigDir(), 0o700)
	if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(lf)
		defer lf.Close()
	}
	log.Printf("=== Orbital v%s startup pid=%d ===", config.Version, os.Getpid())
	defer func() {
		if r := recover(); r != nil {
			log.Printf("PANIC: %v", r)
			showDialog("Orbital could not open", "Orbital had a problem opening.\nLog: "+logPath+"\nPlease try again, or send the log file.", "Orbital খুলতে পারেনি", "Orbital খুলতে সমস্যা হয়েছে।\nলগ: "+logPath+"\nআবার চেষ্টা করুন, না হলে লগ ফাইলটি পাঠান।")
		}
	}()
	portFlag := flag.Int("port", 47891, "Local HTTP port (bound to 127.0.0.1)")
	noWindow := flag.Bool("headless", false, "Run without opening the desktop app window")
	showVersion := flag.Bool("version", false, "Print version and exit")
	postUpdate := flag.Bool("post-update", false, "Relaunched by updater: wait for old instance to exit")
	flag.Parse()
	if *showVersion {
		fmt.Printf("Orbital Agent v%s (%s/%s)\n", config.Version, runtime.GOOS, runtime.GOARCH)
		return
	}

	system.Init()
	system.CleanupOldBinary()
	if !*noWindow {
		// Self-update relaunch: old process may still hold the lock for
		// a moment (also when an OLD version relaunched us without the
		// flag but left a .old sibling). Wait instead of signaling+exit.
		if *postUpdate || updateSiblingOld() {
			acquired := false
			for i := 0; i < 150; i++ {
				if release, ok := config.AcquireInstanceLock(); ok {
					defer release()
					acquired = true
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if !acquired {
				// Never signal the OLD instance after an update: it is
				// the version being replaced.
				showDialog("Orbital update", "The old Orbital has not closed yet.\nClose OrbitalAgent from Task Manager, then open it again.", "Orbital আপডেট", "পুরোনো Orbital এখনো বন্ধ হয়নি।\nটাস্ক ম্যানেজার থেকে OrbitalAgent বন্ধ করে আবার খুলুন।")
				return
			}
			goto locked
		}
		if release, ok := config.AcquireInstanceLock(); ok {
			defer release()
		} else {
			log.Printf("second instance: signaling first to re-show window")
			if signalExistingInstance() {
				return
			}
			showDialog("Orbital is already running", "Orbital is already open but not responding.\nClose OrbitalAgent from Task Manager, then open it again.", "Orbital আগেই চলছে", "Orbital আগেই খোলা আছে কিন্তু সাড়া দিচ্ছে না।\nটাস্ক ম্যানেজার থেকে OrbitalAgent বন্ধ করে আবার খুলুন।")
			return
		}
	}
locked:
	store := config.NewStore()

	// One universal exe: auto-adapt feed to RAM, but never overwrite a
	// user-chosen or battery-capped setting.
	stats := system.SafeStats()
	fps, width, quality, label := system.RAMProfile(stats.MemoryTotalMB)
	if !store.Get().ScreenUserSet {
		_, _ = store.Update(func(c *config.Config) {
			c.ScreenFPS, c.ScreenMaxWidth, c.ScreenQuality = fps, width, quality
		})
	}

	ln, actualPort, err := listenLocal(*portFlag)
	if err != nil {
		log.Printf("bind failed: %v", err)
		showDialog("Orbital could not open", "The local server did not start. Log: "+logPath, "Orbital খুলতে পারেনি", "লোকাল সার্ভার চালু হয়নি। লগ: "+logPath)
		return
	}
	a := &app{
		creds: credstore.NewFile(config.ConfigDir()), headless: *noWindow,
		store: store, eng: brain.New(), sessions: security.NewSessions(),
		approvals: security.NewApprovals(), port: actualPort, perfLabel: label,
		whisper: whisper.New(config.ConfigDir()),
		tunnel:  tunnel.New(config.ConfigDir(), actualPort),
		relay:   relay.NewClient(),
		brains:  brainpkg.New(config.ConfigDir()),
		learn:   learning.New(config.ConfigDir()), ramTotalMB: stats.MemoryTotalMB,
	}
	go func() { _ = a.whisper.EnsureBundled() }() // bundled voice, first-run extract
	if !*noWindow {                               // headless never writes instance.json
		a.instanceTok = newInstanceToken()
		writeInstanceFile(actualPort, a.instanceTok)
	}
	a.ai = aiconnect.New(store, a.creds)
	a.ai.OpenBrowser = system.OpenBrowser
	// MuseEnabled follows tunnel OR relay state (v7.0 B1).
	a.installBridgeCallbacks()
	_, _ = store.Update(func(c *config.Config) { c.MuseEnabled = false })
	{ // persisted share scope + background mode
		cfg0 := a.store.Get()
		system.SetShareScope(cfg0.ShareScope, cfg0.ShareWindow, cfg0.ShareArea)
		system.SetBackgroundMode(cfg0.ControlMode == "background")
	}
	system.SetOwnWindowRectProvider(func() []image.Rectangle {
		if a.uiMgr == nil {
			return nil
		}
		return a.uiMgr.OwnRects()
	})
	a.uiMgr = ui.NewManager(ui.Callbacks{
		OnToggle: func() { _, _ = a.uiMgr.TogglePill() },
		OnStop:   func() { a.stopAll() },
		OnQuit:   func() { a.quitApp() }, // tray Quit: everything exits
		OnSettings: func() {
			a.settingsSeq.Add(1)
			_ = a.uiMgr.ShowPill()
			if runtime.GOOS == "windows" {
				_ = a.uiMgr.ResizePill(ui.PillBig)
			} else {
				_ = a.uiMgr.ResizePill(ui.PillExpanded)
			}
		},
		OnReset:  func() { _ = a.uiMgr.ResetPosition() },
		Language: func() string { return store.Get().Language },
	})
	system.SetCompanionHook(func(x, y int, kind string) {
		if a.uiMgr == nil {
			return
		}
		if kind == "pulse" {
			_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayCircle, X: x, Y: y, Radius: 30, DurationMS: 900})
		} else {
			_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayPointer, X: x, Y: y, DurationMS: 1200})
		}
	})
	if !*noWindow {
		done := make(chan error, 1)
		go func() { done <- a.uiMgr.Start() }()
		select {
		case err := <-done:
			if err != nil {
				log.Printf("ui manager start (non-fatal): %v", err)
			}
		case <-time.After(5 * time.Second):
			log.Printf("ui manager start timeout (non-fatal, continuing)")
		}
	}
	mcpSrv := &muse.Server{Store: store, Approvals: a.approvals, IsStopped: system.IsStopped, Token: a.museToken, Gate: a.actionGate(),
		Speak: voice.Speak, OnStop: a.stopAll,
		Overlay: func(kind string, x, y int, text string) error {
			if kind == "clear" {
				return a.uiMgr.ClearOverlay()
			}
			return a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayKind(kind), X: x, Y: y, Radius: 36, Text: text, DurationMS: 6000})
		},
		Status: func() map[string]any {
			st := a.connectStatus()
			return map[string]any{"bridgeState": st["state"], "provider": st["provider"],
				"brainSelection": a.ai.Selection(), "pendingUserCommands": a.museQueueLen()}
		},
		OnCall:      a.onMuseCall,
		NextCommand: a.nextMuseCommand, WaitCommand: a.nextMuseCommandWait, Reply: a.pushMuseReply, SendFileChunk: a.receiveReplyFileChunk}

	a.mcpSrv = mcpSrv
	a.installBridgeCallbacks()
	mux := http.NewServeMux()
	staticSub, err := fs.Sub(web.StaticFS, "static")
	if err != nil {
		log.Printf("ui mount failed: %v", err)
		showDialog("Orbital could not open", "The interface did not load. Log: "+logPath, "Orbital খুলতে পারেনি", "ইন্টারফেস লোড হয়নি। লগ: "+logPath)
		return
	}
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.FileServer(http.FS(staticSub)).ServeHTTP(w, r)
	}))
	mux.Handle("/mcp", a.mcpHandler())
	mux.HandleFunc("/auth", a.handleAuth)
	mux.HandleFunc("/internal/show", a.handleShow)
	mux.HandleFunc("/internal/quit", a.handleInternalQuit)
	a.routes(mux)

	srv := &http.Server{
		Handler:           a.guard(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		// No WriteTimeout: MCP tools (speak/capture/approval) can run
		// long; response framing is handled per-write in writeRPC.
	}
	log.Printf("Orbital Agent v%s running locally (no API key required)", config.Version)
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("server error: %v", err)
		}
	}()
	updater.OnBeforeExit = func() { a.stopAll(); a.llmManager().Unload(); a.uiMgr.Close(); killNativeShell(); removeInstanceFile() }
	system.MarkHealthyAndCleanupOld() // server up: new build proven, .old may go
	if note := updater.ConfirmPendingUpdate(); note != "" {
		a.updateNote.Store(note) // updated:vX or failed:ID:... (shown once)
		log.Printf("update pending confirm: %s", note)
	}
	if store.Get().AutoCheckUpdates {
		go a.autoCheckUpdates()
	}
	go a.autoReconnectMuse() // permanent pairing survives restart/update
	go a.museReconnectWatchdog()
	if !*noWindow {
		go a.launchWindow()
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	a.stopAll()
	a.llmManager().Unload()
	killNativeShell() // macOS: signal quit leaves nothing behind
	removeInstanceFile()
	_ = srv.Close()
}

func updateSiblingOld() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	_, err = os.Stat(exe + ".old")
	return err == nil
}

func instanceFile() string { return filepath.Join(config.ConfigDir(), "instance.json") }
func writeInstanceFile(port int, token string) {
	b, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid(), "token": token})
	_ = os.WriteFile(instanceFile(), b, 0o600)
}
func removeInstanceFile() { _ = os.Remove(instanceFile()) }

// newInstanceToken: crypto-random, rotated every startup, never persisted
// separately (instance.json is 0600 and deleted on exit).
func newInstanceToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
func signalExistingInstance() bool {
	b, err := os.ReadFile(instanceFile())
	if err != nil {
		return false
	}
	var v struct {
		Port  int    `json:"port"`
		Token string `json:"token"`
	}
	if json.Unmarshal(b, &v) != nil || v.Port == 0 {
		return false
	}
	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/internal/show", v.Port), nil)
	req.Header.Set("X-Orbital-Instance", v.Token)
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}
func (a *app) handleShow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || a.instanceTok == "" || !security.Equal(r.Header.Get("X-Orbital-Instance"), a.instanceTok) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	a.uiSeen.Store(false)
	go a.launchWindow()
	w.WriteHeader(http.StatusOK)
}

// handleInternalQuit: macOS shell Quit/Cmd+Q/close tells backend to
// exit fully (instance-token protected, same as /internal/show).
func (a *app) handleInternalQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || a.instanceTok == "" || !security.Equal(r.Header.Get("X-Orbital-Instance"), a.instanceTok) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusOK)
	go func() { time.Sleep(100 * time.Millisecond); a.quitApp() }()
}

// launchWindow (v4): native WebView2 window we create ourselves.
// No Edge --app, no FindWindow, no restyle race. If the WebView2
// runtime is missing, Bangla dialog + Microsoft download page.
type windowResult int

const (
	windowFailed windowResult = iota
	windowAlreadyOpen
	windowClosed
)

func (a *app) quitApp() {
	if !a.quitting.CompareAndSwap(false, true) {
		return // single-flight: tray/panel/window-close race safe
	}
	a.stopAll()
	a.llmManager().Unload() // free model RAM + kill sidecar on quit
	if a.uiMgr != nil {
		a.uiMgr.Close()
	}
	killNativeShell() // macOS: no orphan pill/menu-bar shell
	removeInstanceFile()
	os.Exit(0)
}

func (a *app) autoCheckUpdates() {
	time.Sleep(20 * time.Second)
	st := updater.Check()
	switch st.State {
	case "available":
		a.updateNote.Store("available")
		log.Printf("auto update check: newer version available")
	case "up_to_date":
		a.updateNote.Store("up_to_date")
	default: // error: NEVER claim up-to-date
		a.updateNote.Store("error")
		log.Printf("auto update check failed: %s", st.Message)
	}
}

// museToken: DPAPI credstore (migrates legacy plaintext config token).
func (a *app) museToken() string {
	a.tokenMu.Lock()
	defer a.tokenMu.Unlock()
	if a.creds == nil {
		a.creds = credstore.NewMemory()
	}
	if ge, ok := a.creds.(interface {
		GetErr(string) (string, bool, error)
	}); ok {
		tok, found, err := ge.GetErr("muse:pairing-token")
		if err != nil {
			// Saved pairing unreadable: never silently mint a new
			// room Muse does not know. Empty token fails closed;
			// explicit Disconnect is the re-pair path.
			log.Printf("pairing token unreadable; not rotating")
			return a.tokenCache
		}
		if found && tok != "" {
			a.tokenCache = tok
			return tok
		}
	} else if tok, ok := a.creds.Get("muse:pairing-token"); ok && tok != "" {
		a.tokenCache = tok
		return tok
	}
	if a.tokenCache != "" {
		return a.tokenCache
	}
	if a.store != nil {
		if legacy := a.store.Get().MuseToken; legacy != "" {
			if err := a.creds.Set("muse:pairing-token", legacy); err == nil {
				if back, ok := a.creds.Get("muse:pairing-token"); ok && back == legacy {
					_, _ = a.store.Update(func(c *config.Config) { c.MuseToken = "" })
				}
			}
			a.tokenCache = legacy
			return legacy
		}
		if a.store.Get().MusePaired && !a.pairingFresh.Load() {
			// Paired but token missing/unreadable: fail closed
			// instead of rotating into a room Muse never heard of.
			log.Printf("paired but pairing token missing; not rotating")
			return ""
		}
	}
	return a.rotateMuseTokenLocked()
}
func (a *app) relayClient() *relay.Client {
	if a.relay == nil {
		a.relay = relay.NewClient()
		a.relay.SetStateCallback(func(string) { a.onBridgeState() })
	}
	return a.relay
}

// onBridgeState runs on every tunnel/relay transition: keep
// MuseEnabled truthful and, the moment a transport becomes ready,
// start end-to-end verification of its public endpoint (async;
// never blocks the transport callback, holds no locks while the
// verification HTTP runs).
func (a *app) onBridgeState() {
	a.refreshMuseEnabled()
	if ts, rs := a.bridgeStates(); ts != "ready" && rs != "ready" {
		a.clearVerification() // Ready is live, not cached
	} else if rs == "ready" && !a.relayVerifySkip.Load() {
		a.relaySkip.Store(false)
	}
	a.kickVerificationIfReady()
}

// bridgeStates returns (tunnelState, relayState).
func (a *app) bridgeStates() (string, string) {
	tunnelState := "stopped"
	if a.tunnel != nil {
		if st, ok := a.tunnel.Status()["state"].(string); ok && st != "" {
			tunnelState = st
		}
	}
	relayState, _ := a.relayClient().Status(true)["relayState"].(string)
	if relayState == "" {
		relayState = "stopped"
	}
	return tunnelState, relayState
}

// refreshMuseEnabled recomputes MuseEnabled from BOTH transports
// (v7.0 B1: tunnel callback used to clear a ready relay, relay
// callback never reset false). Relay "connecting" also enables:
// its WSS nonce-verify round-trip must reach the MCP handler
// (bearer-token auth still applies) before it can become ready.
// The stop latch always wins.
func (a *app) refreshMuseEnabled() {
	if a.store == nil {
		return
	}
	tunnelState, relayState := a.bridgeStates()
	// Pause stops work, not the connection: MCP's stopped gate
	// refuses actions/capture but keeps ping/status/queue/reply.
	_ = system.IsStopped()
	enabled := tunnelState == "ready" || relayState == "ready" || relayState == "connecting"
	_, _ = a.store.Update(func(c *config.Config) { c.MuseEnabled = enabled })
}

func (a *app) installBridgeCallbacks() {
	if a.tunnel != nil {
		a.tunnel.SetStateCallback(func(string) { a.onBridgeState() })
	}
	a.relayClient().SetStateCallback(func(string) { a.onBridgeState() })
}

// relayURL precedence: env override > user setting >
// build-time default (config.DefaultRelayURL, -ldflags -X).
// A dead relay never clears any of these (see relayFallback), so a
// permanent endpoint survives one failure and is retried on the
// next Connect.
func (a *app) relayURL() string {
	if u := strings.TrimSpace(os.Getenv("ORBITAL_RELAY_URL")); u != "" {
		return strings.TrimSuffix(u, "/")
	}
	if u := strings.TrimSpace(a.store.Get().RelayURL); u != "" {
		return strings.TrimSuffix(u, "/")
	}
	return strings.TrimSuffix(strings.TrimSpace(config.DefaultRelayURL), "/")
}

// setMusePaired persists the permanent-pairing intent.
func (a *app) setMusePaired(v bool) {
	was := a.store != nil && a.store.Get().MusePaired
	_, _ = a.store.Update(func(c *config.Config) { c.MusePaired = v })
	if v && !was {
		a.pairingFresh.Store(true)
	}
	if !v {
		a.pairingFresh.Store(false)
	}
}

// autoReconnectMuse: paired users reconnect on startup with
// the SAME token/room — no copy-paste, survives close/update/restart.
// Relay loop backs off with jitter forever; tunnel fallback may join
// but never stops the relay (see relayFallback).
func (a *app) autoReconnectMuse() {
	if a.store == nil || !a.store.Get().MusePaired {
		return
	}
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	if ts, rs := a.bridgeStates(); ts == "ready" || ts == "connecting" || rs == "ready" || rs == "connecting" {
		return
	}
	a.relaySkip.Store(false)
	a.relayVerifySkip.Store(false)
	gen := a.connectGen.Add(1)
	if a.relayURL() != "" {
		a.relayClient().Start(a.relayURL(), a.museToken(), a.mcpHandler())
		a.refreshMuseEnabled()
		go a.relayFallback(a.connectConsent.Load(), gen, relayFallbackAfter)
		return
	}
	if a.tunnel != nil {
		_ = a.tunnel.Start(false) // helper present only; never downloads unasked
		a.refreshMuseEnabled()
	}
}

// museReconnectWatchdog: paired means keep trying until explicit
// Disconnect — network return, helper appearing, dead relay URL
// fixed, or a boot-time failure must not strand the pairing.
func (a *app) museReconnectWatchdog() {
	for {
		time.Sleep(30 * time.Second)
		if a.store != nil && a.store.Get().MusePaired {
			a.autoReconnectMuse()
		}
	}
}

// currentBridgeEndpoint is the ONE public MCP endpoint copy would
// hand to Muse right now: relay first (stable), else tunnel
// PublicURL+/mcp. ready=false when no transport is ready or the
// tunnel address is not a public https URL (never localhost).
func (a *app) currentBridgeEndpoint() (endpoint, provider string, ready bool) {
	if a.bridgeEndpointFn != nil {
		return a.bridgeEndpointFn()
	}
	tunnelState, relayState := a.bridgeStates()
	if relayState == "ready" && !a.relayVerifySkip.Load() {
		a.relaySkip.Store(false)
	}
	if a.relaySkip.Load() && tunnelState == "ready" && a.tunnel != nil {
		if u := a.tunnel.PublicURL(); u != "" && strings.HasPrefix(u, "https://") &&
			!strings.Contains(u, "127.0.0.1") && !strings.Contains(u, "localhost") {
			return strings.TrimSuffix(u, "/") + "/mcp", "tunnel", true
		}
	}
	if relayState == "ready" {
		if ep := a.relayClient().Endpoint(); ep != "" {
			return ep, "relay", true
		}
		return "", "relay", false
	}
	if tunnelState == "ready" && a.tunnel != nil {
		u := a.tunnel.PublicURL()
		if u != "" && strings.HasPrefix(u, "https://") &&
			!strings.Contains(u, "127.0.0.1") && !strings.Contains(u, "localhost") {
			return strings.TrimSuffix(u, "/") + "/mcp", "tunnel", true
		}
		return "", "tunnel", false
	}
	return "", "", false
}

// --- v7.7 bridge verification: Ready only after ping+observe ---
//
// Transport "ready" (relay WSS up / tunnel URL issued) used to be
// reported as Ready even when desktop_observe truncated through
// the real public endpoint. Now connectStatus stays
// connecting/"Verifying screen..." until verifyBridge passes
// through that exact endpoint, and copy refuses until then.

const (
	bridgeVerifyAttempts = 5
	bridgeVerifyTimeout  = 20 * time.Second
	// a verified bridge is re-verified after this TTL —
	// Ready is live, never a forever-cached claim.
	bridgeVerifyTTL = 5 * time.Minute
)

// Atomic: tests shorten it while verify goroutines may be reading.
var bridgeVerifyRetryDelay = func() *atomic.Int64 {
	var v atomic.Int64
	v.Store(int64(350 * time.Millisecond))
	return &v
}()

// verificationKey scopes the cache to one endpoint + pairing-token
// generation: a new tunnel URL or a rotated token re-verifies.
func (a *app) verificationKey(endpoint string) string {
	return endpoint + "\x00" + strconv.FormatUint(a.tokenGen.Load(), 10)
}

func (a *app) clearVerification() {
	a.verifyMu.Lock()
	a.verifyGen++ // in-flight results become stale and are dropped
	a.verifyKey, a.verifyState, a.verifyDiag, a.verifyAt = "", "", nil, time.Time{}
	a.verifyMu.Unlock()
}

// cachedVerifyState returns the cached state for endpoint when it
// is still fresh: verified entries expire after bridgeVerifyTTL
// and must re-verify; verifying/failed/degraded keep their own
// retry paths.
func (a *app) cachedVerifyState(endpoint string) (string, bool) {
	a.verifyMu.Lock()
	defer a.verifyMu.Unlock()
	if a.verifyKey != a.verificationKey(endpoint) || a.verifyState == "" {
		return "", false
	}
	if a.verifyState == "verified" && !a.verifyAt.IsZero() &&
		time.Since(a.verifyAt) > bridgeVerifyTTL {
		return "", false // stale Ready: re-verify
	}
	return a.verifyState, true
}

// clearMuseConnected drops the last-call proof (rotate/disconnect/
// stop): Muse must call again under the current token generation
// before anything may claim Connected.
func (a *app) clearMuseConnected() {
	a.museLastCall.Store(0)
	a.museConnectedGen.Store(^uint64(0)) // sentinel: never == tokenGen
}

// museConnectedNow: verified bridge AND a real Muse call under
// the current token generation.
func (a *app) museConnectedNow(verified bool) bool {
	return verified && a.museProofCurrent()
}

func lastMuseCallAgeSec(a *app) int64 {
	last := a.museLastCall.Load()
	if last <= 0 {
		return -1
	}
	return int64(time.Since(time.Unix(0, last)).Seconds())
}

// ensureVerification returns verifying|verified|failed for this
// endpoint, starting the async check on first sight of the
// endpoint+token generation. It never waits for the HTTP: callers
// (status polls, transport callbacks, connect handler under
// connectMu) must not block, and the check itself calls back into
// our own MCP handler through the tunnel/relay, so holding any
// lock across it could deadlock.
func (a *app) ensureVerification(endpoint, provider string) string {
	if endpoint == "" || system.IsStopped() {
		return "verifying"
	}
	if state, fresh := a.cachedVerifyState(endpoint); fresh {
		return state
	}
	// Mint the pairing token if absent BEFORE keying the cache:
	// first-ever museToken() rotates, which would otherwise clear
	// the in-flight entry and double-verify.
	_ = a.museToken()
	key := a.verificationKey(endpoint)
	if state, fresh := a.cachedVerifyState(endpoint); fresh {
		return state
	}
	a.verifyMu.Lock()
	a.verifyGen++
	gen := a.verifyGen
	a.verifyKey, a.verifyState, a.verifyAt = key, "verifying", time.Now()
	a.verifyMu.Unlock()
	go func() {
		err := a.verifyBridge(endpoint)
		diag := verifyDiagOf(err)
		a.verifyMu.Lock()
		if a.verifyGen != gen || a.verifyKey != key {
			a.verifyMu.Unlock()
			return // superseded (disconnect/rotate/new endpoint)
		}
		a.verifyDiag = diag
		a.verifyAt = time.Now()
		if err == nil {
			a.verifyState = "verified"
		} else if isSlowCaptureVerify(err) {
			// Ping proved the endpoint; slow free tunnel must not
			// fail the whole connect. v7.23.3: degraded is NOT
			// Ready (state stays connecting, copy refuses); the
			// auto-retry below keeps trying capture.
			a.verifyState = "degraded"
		} else {
			a.verifyState = "failed"
		}
		a.verifyMu.Unlock()
		if err != nil {
			log.Printf("bridge verify failed provider=%s", provider) // never endpoint/token
			go func() {
				time.Sleep(25 * time.Second)
				a.verifyMu.Lock()
				if a.verifyKey == key && (a.verifyState == "failed" || a.verifyState == "degraded") {
					a.verifyKey, a.verifyState = "", ""
				}
				a.verifyMu.Unlock()
				a.kickVerificationIfReady()
			}()
			if provider == "relay" {
				a.relayVerifyFallback(key)
			}
		}
	}()
	return "verifying"
}

// kickVerificationIfReady starts verification as soon as a
// transport reports ready, without waiting for a status poll.
func (a *app) kickVerificationIfReady() {
	if endpoint, provider, ready := a.currentBridgeEndpoint(); ready {
		a.ensureVerification(endpoint, provider)
	}
}

// relayVerifyFallback: the relay transport is up but observe does
// not survive it. Same attempt, fall back to the tunnel (keeping
// the relay URL for the next Connect) instead of stranding the
// user on a Ready that cannot show the screen. Only if the tunnel
// also fails verification does status become failed+Retry.
func (a *app) relayVerifyFallback(failedKey string) {
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	if system.IsStopped() || a.relaySkip.Load() {
		return
	}
	// Revalidate under connectMu: a disconnect/reconnect may have
	// raced us while verification ran.
	a.verifyMu.Lock()
	stillFailed := a.verifyKey == failedKey && a.verifyState == "failed"
	a.verifyMu.Unlock()
	endpoint, provider, ready := a.currentBridgeEndpoint()
	if !stillFailed || !ready || provider != "relay" ||
		a.verificationKey(endpoint) != failedKey {
		return
	}
	a.relaySkip.Store(true)
	a.relayVerifySkip.Store(true)
	a.clearVerification()
	if !a.store.Get().MusePaired {
		a.relayClient().Stop() // paired: same room keeps retrying
	}
	if ts, _ := a.bridgeStates(); ts != "ready" && ts != "connecting" &&
		ts != "needs_download" && a.tunnel != nil {
		_ = a.tunnel.Start(a.connectConsent.Load())
	}
	a.refreshMuseEnabled()
	a.kickVerificationIfReady() // tunnel may already be ready
}

// verifyBridge proves the public endpoint end to end: external
// POST desktop_ping (must answer orbital-ok) + desktop_observe
// maxWidth=320 (complete JSON, image data or frameId+data), with
// the bearer pairing token, up to 3 attempts. The
// "orbital_verify" argument marks these as self-checks: the relay
// does not count them as Muse activity, mcpHandler keeps them
// from marking Muse connected, and ping/observe never touch the
// Muse command queue. desktop_observe capture is the existing
// privacy-safe path.
func (a *app) verifyBridge(endpoint string) error {
	token := a.museToken()
	if token == "" {
		return fmt.Errorf("verify: no pairing token")
	}
	var lastErr error
	for attempt := 1; attempt <= bridgeVerifyAttempts; attempt++ {
		if attempt > 1 {
			time.Sleep(time.Duration(bridgeVerifyRetryDelay.Load()) * time.Duration(attempt-1))
		}
		if system.IsStopped() {
			return fmt.Errorf("verify: stopped")
		}
		if lastErr = a.verifyBridgeOnce(endpoint, token); lastErr == nil {
			return nil
		}
	}
	return lastErr
}

func (a *app) verifyBridgeOnce(endpoint, token string) error {
	ping, err := postVerifyTool(endpoint, token, "desktop_ping",
		map[string]any{"orbital_verify": true})
	if err != nil {
		return tagVerifyErr("ping", false, err)
	}
	if !strings.Contains(verifyContentText(ping), "orbital-ok") {
		return &verifyError{Stage: "ping", Reason: "bad_ping", Detail: "ping did not answer orbital-ok"}
	}
	// full observe JPEG truncates on quick tunnels (verify_failed
	// on laptop despite ping ok). Chunk part 0 (~6KB) proves capture+
	// frame integrity through same endpoint reliably.
	// Smaller capture (160px) + adaptive timeout + capture-only
	// retries: slow free tunnels (localhost.run busy tier) timed
	// out the old 320px/20s single shot though ping was fine.
	var observe []verifyContent
	for capTry, timeout := range []time.Duration{25 * time.Second, 40 * time.Second, 60 * time.Second} {
		observe, err = postVerifyToolTimeout(endpoint, token, "capture_screen_chunk",
			map[string]any{"part": 0, "maxWidth": 160, "orbital_verify": true}, timeout)
		if err == nil {
			break
		}
		if capTry == 2 {
			return tagVerifyErr("capture", true, err)
		}
		time.Sleep(time.Duration(bridgeVerifyRetryDelay.Load()) * time.Duration(capTry+1) * 6) // ~2s/4s prod, tests shorten
	}
	text := verifyContentText(observe)
	if strings.Contains(text, "Observe failed") || strings.Contains(text, "Capture failed") || strings.Contains(text, "screen permission missing") || strings.Contains(text, "[helper_") || strings.Contains(text, "[preflight_failed]") || strings.Contains(text, "[screen_permission_missing]") {
		reason := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
		if len(reason) > 300 {
			reason = reason[:300]
		}
		// Distinct reasons: helper compile/transport and
		// preflight failure are not permission missing.
		r := "capture_failed"
		switch {
		case strings.Contains(text, "[helper_compile_failed]"):
			r = "helper_compile_failed"
		case strings.Contains(text, "[helper_signing_failed]"):
			r = "helper_signing_failed"
		case strings.Contains(text, "[packaged_helper_missing]"):
			r = "packaged_helper_missing"
		case strings.Contains(text, "[helper_unavailable]"):
			r = "helper_unavailable"
		case strings.Contains(text, "[helper_transport_failed]"):
			r = "helper_transport_failed"
		case strings.Contains(text, "[preflight_failed]"):
			r = "preflight_failed"
		case strings.Contains(text, "screen permission missing"), strings.Contains(text, "[screen_permission_missing]"):
			r = "permission_missing"
		}
		return &verifyError{Stage: "capture", Reason: r, PingOK: true, Detail: reason}
	}
	for _, c := range observe {
		if c.Type == "image" && c.Data != "" {
			if raw, derr := base64.StdEncoding.DecodeString(c.Data); derr == nil && len(raw) >= 32 {
				return nil
			}
			return &verifyError{Stage: "capture", Reason: "no_image", PingOK: true, Detail: "image data invalid"}
		}
	}
	if strings.Contains(text, "frameId=") && strings.Contains(text, "data=") {
		return nil // chunked-capture style proof of a frame
	}
	return &verifyError{Stage: "capture", Reason: "no_image", PingOK: true, Detail: "returned no image"}
}

type verifyContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Data string `json:"data"`
}

func verifyContentText(content []verifyContent) string {
	var b strings.Builder
	for _, c := range content {
		b.WriteString(c.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

// postVerifyTool POSTs one MCP tools/call to the public endpoint.
// Complete-JSON parse is the truncation check: a cut observe body
// fails Unmarshal (or ReadAll on a Content-Length mismatch).
// Redirects are refused so the bearer token never follows one.
type verifyError struct {
	Stage, Reason, Detail string
	HTTPStatus            int
	PingOK                bool
}

func (e *verifyError) Error() string {
	return fmt.Sprintf("verify %s %s http=%d pingOk=%v: %s", e.Stage, e.Reason, e.HTTPStatus, e.PingOK, e.Detail)
}
func tagVerifyErr(stage string, pingOK bool, err error) error {
	if ve, ok := err.(*verifyError); ok {
		ve.Stage, ve.PingOK = stage, pingOK
		return ve
	}
	return &verifyError{Stage: stage, Reason: "unreachable", PingOK: pingOK, Detail: err.Error()}
}
func isSlowCaptureVerify(err error) bool {
	ve, ok := err.(*verifyError)
	if !ok || !ve.PingOK || ve.Stage != "capture" {
		return false
	}
	switch ve.Reason {
	case "timeout", "truncated", "unreachable":
		return true
	case "http_status":
		return ve.HTTPStatus >= 502 // tunnel gateway busy/slow
	}
	return false
}
func verifyDiagOf(err error) map[string]any {
	d := map[string]any{"verifyStage": "capture", "verifyReason": "ok", "verifyPingOk": true, "verifyCaptureOk": err == nil, "verifyHttpStatus": 200}
	if ve, ok := err.(*verifyError); ok {
		d["verifyStage"], d["verifyReason"], d["verifyPingOk"], d["verifyHttpStatus"], d["verifyDetail"] = ve.Stage, ve.Reason, ve.PingOK, ve.HTTPStatus, ve.Detail
	} else if err != nil {
		d["verifyReason"], d["verifyDetail"] = "error", err.Error()
	}
	perm := system.CheckPermissions()
	d["permissionScreen"], d["permissionAccessibility"] = perm.Screen, perm.Accessibility
	d["bundlePath"], d["inApplications"], d["signing"] = perm.BundlePath, perm.InApplications, perm.Signing
	d["helperErrorCode"], d["helperError"] = perm.HelperErrorCode, perm.HelperError
	d["packagedHelperMissing"], d["screenKnown"] = perm.PackagedHelperMissing, perm.ScreenKnown
	d["captureHelper"], d["captureIdentity"] = perm.CaptureHelper, perm.CaptureIdentity
	d["codeIdentifier"], d["signature"], d["teamIdentifier"] = perm.CodeIdentifier, perm.Signature, perm.TeamIdentifier
	d["cdHash"], d["designatedRequirement"] = perm.CDHash, perm.DesignatedRequirement
	d["helperCdHash"], d["helperDesignatedRequirement"] = perm.HelperCDHash, perm.HelperDesignatedReq
	d["reapprovalMayBeNeeded"] = perm.ReapprovalMayBeNeeded
	return d
}
func postVerifyTool(endpoint, token, tool string, args map[string]any) ([]verifyContent, error) {
	return postVerifyToolTimeout(endpoint, token, tool, args, bridgeVerifyTimeout)
}
func postVerifyToolTimeout(endpoint, token, tool string, args map[string]any, timeout time.Duration) ([]verifyContent, error) {
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": "orbital-verify-" + tool, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("verify: bad endpoint")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Connection", "close") // no keep-alive reuse across tunnels
	client := &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		reason := "unreachable"
		if os.IsTimeout(err) || strings.Contains(err.Error(), "Timeout") || strings.Contains(err.Error(), "deadline") {
			reason = "timeout"
		}
		return nil, &verifyError{Reason: reason, Detail: tool + " " + reason}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, &verifyError{Reason: "truncated", HTTPStatus: resp.StatusCode, Detail: tool + " response truncated"}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &verifyError{Reason: "http_status", HTTPStatus: resp.StatusCode, Detail: fmt.Sprintf("%s status %d", tool, resp.StatusCode)}
	}
	var rpc struct {
		Result *struct {
			Content []verifyContent `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &rpc); err != nil {
		return nil, &verifyError{Reason: "truncated", HTTPStatus: resp.StatusCode, Detail: tool + " response incomplete/truncated"}
	}
	if rpc.Error != nil || rpc.Result == nil {
		return nil, &verifyError{Reason: "capture_failed", HTTPStatus: resp.StatusCode, Detail: tool + " returned an error"}
	}
	return rpc.Result.Content, nil
}

// onMuseCall marks Muse connected on a real authenticated MCP
// call. Self-verification calls run under museCallMu (mcpHandler),
// so their TryLock fails and they never mark Muse connected.
func (a *app) onMuseCall(tool string) {
	if a.museCallMu.TryLock() {
		a.museLastCall.Store(time.Now().UnixNano())
		a.museConnectedGen.Store(a.tokenGen.Load())
		a.museCallMu.Unlock()
	}
}

// mcpHandler wraps the MCP server for both transports (tunnel via
// /mcp, relay via Start handler). Self-verification calls
// (desktop_ping/desktop_observe with orbital_verify=true) run
// under museCallMu so the OnCall TryLock fails and they never
// mark Muse connected; every other call is untouched.
func (a *app) mcpHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv := a.mcpSrv
		if srv == nil {
			http.Error(w, "bridge not ready", http.StatusServiceUnavailable)
			return
		}
		if isBridgeVerifyRequest(r) {
			a.museCallMu.Lock()
			defer a.museCallMu.Unlock()
		}
		srv.ServeHTTP(w, r)
	})
}

// isBridgeVerifyRequest peeks at the JSON-RPC body (restoring it
// for the MCP handler) and matches exactly the self-check shape.
func isBridgeVerifyRequest(r *http.Request) bool {
	if r.Method != http.MethodPost || r.Body == nil {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	if err != nil || len(body) > 1<<20 {
		return false
	}
	var req struct {
		Method string `json:"method"`
		Params struct {
			Name      string `json:"name"`
			Arguments struct {
				OrbitalVerify bool `json:"orbital_verify"`
			} `json:"arguments"`
		} `json:"params"`
	}
	if json.Unmarshal(body, &req) != nil || req.Method != "tools/call" ||
		!req.Params.Arguments.OrbitalVerify {
		return false
	}
	return req.Params.Name == "desktop_ping" || req.Params.Name == "desktop_observe" || req.Params.Name == "capture_screen_chunk"
}

// connectStatus merges relay + tunnel with three lights. v7.7:
// state=ready ONLY after bridge verification (ping+observe through
// the public endpoint) passes for the current endpoint+token
// generation; until then connecting/"Verifying screen...", and
// failed with plain EN/BN + Retry when verification fails.
func (a *app) connectStatus() map[string]any {
	st := a.tunnel.Status()
	rs := a.relayClient().Status(true)
	for k, v := range rs {
		st[k] = v
	}
	st["relayVerified"] = rs["verified"] // relay-internal nonce check
	// Relay vs tunnel fallback are separate stages (v7.21 diagnostics):
	// never merge them into one vague "connection failed".
	st["tunnelStage"] = st["stage"]
	st["relayStage"] = rs["relayState"]
	st["transport"] = "tunnel"
	st["verified"] = false // end-to-end bridge verification
	st["bridgeVerified"] = false
	st["verifyState"] = ""
	st["tokenGen"] = a.tokenGen.Load()
	st["museConnectedGen"] = a.museConnectedGen.Load()
	st["museConnected"] = false
	st["paired"] = a.store != nil && a.store.Get().MusePaired
	endpoint, provider, transportReady := a.currentBridgeEndpoint()
	if transportReady {
		st["museConnected"] = a.museProofCurrent()
		st["transportState"] = "ready"
		if provider == "relay" {
			st["provider"] = "relay"
		} else if provider != "tunnel" && provider != "" {
			st["provider"] = provider
		}
		if system.IsStopped() {
			// Paused, still connected: transport stays up, work stopped.
			vs, _ := a.cachedVerifyState(endpoint)
			verified := vs == "verified"
			if verified {
				st["state"] = "ready"
			} else {
				st["state"] = "connecting"
			}
			st["stateDetail"] = "Paused"
			st["paused"] = true
			st["verified"], st["bridgeVerified"] = verified, verified
			st["verifyState"] = vs
			st["museConnected"] = a.museConnectedNow(verified)
			if st["museConnected"] == true {
				st["stage"] = "Paused — still connected. Press Resume to continue."
				st["stageBn"] = "থামানো আছে — সংযোগ আছে। চালিয়ে যেতে আবার চালু করুন চাপুন।"
			} else {
				st["stage"] = "Paused — Muse is not connected yet. Press Resume to continue."
				st["stageBn"] = "থামানো আছে — Muse এখনো সংযুক্ত নয়। চালিয়ে যেতে আবার চালু করুন চাপুন।"
			}
			st["message"], st["messageBn"] = st["stage"], st["stageBn"]
			return st
		}
		verifyState := a.ensureVerification(endpoint, provider)
		a.verifyMu.Lock()
		for k, v := range a.verifyDiag {
			st[k] = v
		}
		a.verifyMu.Unlock()
		switch verifyState {
		case "verified":
			st["state"], st["stateDetail"] = "ready", "Ready"
			st["verified"], st["bridgeVerified"] = true, true
			st["verifyState"] = "verified"
			// Strip hides only when Muse really called under THIS
			// token generation (JS checks museConnected).
			st["museConnected"] = a.museConnectedNow(true)
			if st["museConnected"] == true {
				st["stage"] = "Muse is connected."
				st["stageBn"] = "Muse সংযুক্ত আছে।"
			} else if a.store != nil && a.store.Get().MusePaired {
				st["stage"] = "Paired — waiting for Muse to reconnect."
				st["stageBn"] = "যুক্ত আছে — Muse আবার সংযুক্ত হওয়ার অপেক্ষা।"
			} else {
				st["stage"] = "Not connected to Muse yet — copy the connect details and paste them to Muse."
				st["stageBn"] = "Muse এখনো সংযুক্ত নয় — কানেক্টের তথ্য কপি করে Muse-এ পেস্ট করুন।"
			}
			st["message"], st["messageBn"] = st["stage"], st["stageBn"]
		case "degraded":
			// degraded != Ready: ping passed, screen check
			// has not. State stays connecting, copy refuses, and
			// the auto-retry keeps trying capture.
			st["state"], st["stateDetail"] = "connecting", "Degraded"
			st["verified"], st["bridgeVerified"] = false, false
			st["verifyState"] = "degraded"
			st["stage"] = "Connection is slow — screen check is still retrying, not Ready yet."
			st["stageBn"] = "সংযোগ ধীর — স্ক্রিন যাচাই আবার চেষ্টা হচ্ছে, এখনো প্রস্তুত নয়।"
			st["message"], st["messageBn"] = st["stage"], st["stageBn"]
		case "failed":
			st["state"], st["stateDetail"] = "failed", "Verify"
			st["verifyState"] = "failed"
			st["errorCode"] = "verify_failed"
			if st["verifyReason"] == nil {
				st["verifyReason"] = "unknown"
			}
			st["stage"] = fmt.Sprintf("Screen check failed (%v: %v) — press Retry.", st["verifyStage"], st["verifyReason"])
			st["stageBn"] = "স্ক্রিন যাচাই হয়নি — সংযোগে আপনার স্ক্রিন দেখা যাচ্ছে না। Retry চাপুন।"
			st["message"], st["messageBn"] = st["stage"], st["stageBn"]
		default: // verifying
			st["state"], st["stateDetail"] = "connecting", "Verifying"
			st["verifyState"] = "verifying"
			st["stage"] = "Verifying screen..."
			st["stageBn"] = "স্ক্রিন যাচাই হচ্ছে…"
			st["message"], st["messageBn"] = st["stage"], st["stageBn"]
		}
		return st
	}
	// A transport claims ready but has no usable public endpoint:
	// never Ready, plain failure instead of spinning forever.
	if rs["relayState"] == "ready" || st["state"] == "ready" {
		st["state"], st["stateDetail"] = "failed", "Verify"
		st["verifyState"] = "failed"
		st["errorCode"] = "verify_failed"
		st["verifyReason"] = "screen_chunk_failed_retry_auto"
		st["stage"] = "Screen check failed — the connection could not show your screen. Press Retry."
		st["stageBn"] = "স্ক্রিন যাচাই হয়নি — সংযোগে আপনার স্ক্রিন দেখা যাচ্ছে না। Retry চাপুন।"
		st["message"], st["messageBn"] = st["stage"], st["stageBn"]
	} else if rs["relayState"] == "failed" && st["state"] != "connecting" &&
		st["state"] != "needs_download" {
		st["state"], st["stateDetail"] = "failed", "Relay"
		st["stage"] = "Relay connection failed — press Retry."
		st["stageBn"] = "রিলে সংযোগ হয়নি — Retry চাপুন।"
		st["message"] = st["stage"]
	} else if rs["relayState"] == "connecting" && !a.relaySkip.Load() && st["state"] != "needs_download" { // paired relay retries in background; tunnel stage shows
		st["state"], st["stateDetail"] = "connecting", "Relay"
		st["stage"] = "Connecting to the relay..."
		st["stageBn"] = "রিলেতে যুক্ত হচ্ছে…"
	}
	return st
}

func (a *app) rotateMuseToken() string {
	a.tokenMu.Lock()
	defer a.tokenMu.Unlock()
	return a.rotateMuseTokenLocked()
}

// rotateMuseTokenLocked: cache keeps the token stable in-process
// even if credstore Set fails (v7.5: no per-read rotation).
func (a *app) rotateMuseTokenLocked() string {
	if a.creds == nil {
		a.creds = credstore.NewMemory()
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return a.tokenCache
	}
	tok := "orb_" + hex.EncodeToString(b)
	if err := a.creds.Set("muse:pairing-token", tok); err != nil {
		log.Printf("pairing token save failed")
	}
	a.tokenCache = tok
	a.tokenGen.Add(1) // new token generation: old verification is void
	a.clearMuseConnected()
	a.clearVerification() // (also drops any in-flight verify result)
	_, _ = a.store.Update(func(c *config.Config) { c.MuseToken = "" })
	return tok
}

// relayFallback: a stale/dead relay must never spin forever
// (installed-version Connect bug). If relay is not ready in 12s,
// stop it for THIS attempt and start the tunnel ladder in the
// same attempt. v7.7: the relay URL is NOT cleared — clearing it
// destroyed a permanent (default/user) endpoint after one
// transient failure. relaySkip marks the tunnel phase of this
// attempt; the next fresh Connect retries the relay first, and a
// repeatedly dead user relay still falls back to the tunnel every
// attempt. gen guards against a timer from an older attempt
// killing a newer one.
var relayFallbackAfter = 12 * time.Second

// after is captured at spawn so tests adjusting relayFallbackAfter
// never race the sleeping goroutine.
func (a *app) relayFallback(consent bool, gen uint64, after time.Duration) {
	time.Sleep(after)
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	if system.IsStopped() || gen != a.connectGen.Load() || a.relaySkip.Load() {
		return
	}
	ts, rs := a.bridgeStates()
	if rs == "ready" {
		a.relaySkip.Store(false)
		a.relayVerifySkip.Store(false) // relay recovered within this attempt
		return
	}
	if ts == "ready" || ts == "connecting" {
		return // tunnel already going
	}
	a.relaySkip.Store(true)
	a.clearVerification()
	if !a.store.Get().MusePaired {
		a.relayClient().Stop() // paired: relay keeps retrying same room
	}
	if a.tunnel != nil {
		_ = a.tunnel.Start(consent)
	}
	a.refreshMuseEnabled()
}

func (a *app) learnStore() *learning.Store {
	a.learnMu.Lock()
	defer a.learnMu.Unlock()
	if a.learn == nil {
		dir := config.ConfigDir()
		if a.store != nil {
			dir = a.store.Dir()
		}
		a.learn = learning.New(dir)
	}
	return a.learn
}

func (a *app) setLastCommand(s string) {
	a.lastCommandMu.Lock()
	a.lastCommand = s
	a.lastCommandMu.Unlock()
}

func (a *app) getLastCommand() string {
	a.lastCommandMu.Lock()
	defer a.lastCommandMu.Unlock()
	return a.lastCommand
}

// focusedPasswordProbe is a test seam for system.FocusedIsPassword.
var focusedPasswordProbe = system.FocusedIsPassword

// recordLearning: command/intent/outcome only; sensitive skipped
// inside the store. Screen content is never recorded. While a
// password field is focused nothing is recorded or shared at all.
func (a *app) recordLearning(command string, resp brain.Response) {
	if !a.store.Get().LearningEnabled {
		return
	}
	if focusedPasswordProbe() {
		return
	}
	intent, outcome := resp.Engine, "reply"
	if len(resp.Steps) > 0 {
		var acts []string
		outcome = "done"
		for _, st := range resp.Steps {
			acts = append(acts, st.Action)
			if st.Status == "failed" {
				outcome = "failed"
			}
			if st.Status == "needs_confirm" {
				outcome = "needs_confirm"
			}
		}
		intent = strings.Join(acts, "+")
	}
	a.learnStore().Record(command, intent, outcome, "")
	a.enqueueLearningShare(command, intent, outcome, "")
	a.setLastCommand(command)
}

func (a *app) launchWindow() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("launchWindow PANIC recovered: %v", r)
		}
	}()
	a.uiSeen.Store(false)
	go a.uiReadyWatchdog()
	code := a.sessions.NewLoginCode()
	url := fmt.Sprintf("http://127.0.0.1:%d/auth?code=%s", a.port, code)
	switch a.openNativeWindow(url) {
	case windowFailed:
		webview2MissingDialog()
		if !a.headless && runtime.GOOS == "windows" {
			// No zombie: dialog shown, everything stops, process exits.
			a.stopAll()
			a.uiMgr.Close()
			removeInstanceFile()
			os.Exit(1)
		}
	case windowAlreadyOpen:
		// regression fix: re-show must NOT stopAll (second
		// double-click used to latch-stop mic/agent/capture).
		log.Printf("native window already open; re-shown")
	case windowClosed:
		log.Printf("native window closed; quitting cleanly (no zombie)")
		a.quitApp()
	}
}

func listenLocal(preferred int) (net.Listener, int, error) {
	if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
		return ln, preferred, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, 0, err
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}

// pingAllowed: 120/min per client IP for the public health marker.
func (a *app) pingAllowed(r *http.Request) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	now := time.Now()
	a.pingMu.Lock()
	defer a.pingMu.Unlock()
	if a.pingHits == nil {
		a.pingHits = map[string][]time.Time{}
	}
	hits := a.pingHits[ip][:0]
	for _, t := range a.pingHits[ip] {
		if now.Sub(t) < time.Minute {
			hits = append(hits, t)
		}
	}
	if len(hits) >= 120 {
		a.pingHits[ip] = hits
		return false
	}
	a.pingHits[ip] = append(hits, now)
	return true
}

// guard: exact local Host, Origin check, session cookie for everything
// except /auth and /mcp (bearer), CSRF header on POSTs.
func (a *app) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; media-src 'self'")
		if r.URL.Path == "/orbital-ping" || r.URL.Path == "/healthz" {
			// Public health marker via tunnel: any Host (trycloudflare)
			// allowed, no secrets/data, rate-limited per client.
			if !a.pingAllowed(r) {
				http.Error(w, "rate limited", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/mcp" {
			next.ServeHTTP(w, r) // bearer-token auth inside; tunnel forwards here
			return
		}
		if !security.ExactLocalHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if !security.OriginOK(r) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/auth" || r.URL.Path == "/internal/show" || r.URL.Path == "/internal/quit" {
			next.ServeHTTP(w, r)
			return
		}
		token := security.TokenFromRequest(r)
		csrf, ok := a.sessions.CSRF(token)
		if !ok {
			http.Error(w, "unauthorized: open Orbital from its app window", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			if !security.Equal(r.Header.Get("X-Orbital-CSRF"), csrf) {
				http.Error(w, "forbidden: bad CSRF token", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		}
		next.ServeHTTP(w, r)
	})
}

func (a *app) handleAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	token, _, ok := a.sessions.Exchange(r.URL.Query().Get("code"))
	if !ok {
		http.Error(w, "login code expired; restart Orbital", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, security.SessionCookie(token))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// stopAll is a LATCH: everything stays stopped until explicit Resume
// (UI button / explicit user action calling /api/resume). No endpoint
// silently resumes. Stop also clears the Wait pause latch: Resume
// must never resurrect a stale paused context.
func (a *app) stopAll() {
	a.stopSeq.Add(1)
	a.actionGate().BumpGeneration() // queued actions abort; holder sees Stopped
	a.metaMu.Lock()
	a.pausedLatch = false
	a.pausedAt = time.Time{}
	a.pauseWindow, a.pauseScreenW, a.pauseScreenH = "", 0, 0
	a.metaMu.Unlock()
	a.cancelInFlightWork() // chat contexts, provider, LLM, CLI, approvals, engine
	a.clearMuseQueue()     // queued Muse commands die with Stop
	if a.uiMgr != nil {
		_ = a.uiMgr.ClearOverlay()
	}
	system.SetStopped(true)
	a.liveVoiceOn.Store(false) // Stop ends the Live Voice call too
	if a.eng != nil {
		a.eng.StopAll()
	}
	if a.approvals != nil {
		a.approvals.CancelAll() // bumps epoch: pending approvals die
	}
	voice.Stop()
	if a.whisper != nil {
		a.whisper.CancelDownload()
		a.whisper.CancelTranscribe()
	}
	a.stopLLMGeneration()
	// Pause/Stop does NOT disconnect Muse: transport, pairing,
	// verification and connected state stay; only running work
	// stops instantly (above) and actions/capture gate on the
	// stopped latch until Resume. Explicit Disconnect is the
	// only path that tears the bridge down.
	a.refreshMuseEnabled() // MuseEnabled=false while stopped
}

// resume is Safe Return: it revalidates current state, clears the
// latches, and returns to the last proven bridge state — a paired
// Muse reconnects with the SAME token/room and must re-verify
// before anything claims Ready. Idempotent: resuming when not
// stopped, or when a reconnect is already connecting/ready, never
// starts a second connection or re-executes queued work (the Muse
// queue was cleared by Stop; approvals died with the epoch bump).
func (a *app) resume() {
	wasStopped := system.IsStopped()
	a.metaMu.Lock()
	a.pausedLatch = false
	a.pausedAt = time.Time{}
	a.pauseWindow, a.pauseScreenW, a.pauseScreenH = "", 0, 0
	a.metaMu.Unlock()
	system.SetStopped(false)
	if a.eng != nil {
		a.eng.ResetStop()
	}
	a.metaMu.Lock()
	a.engStopHeld = false
	a.metaMu.Unlock()
	a.refreshMuseEnabled()
	a.kickVerificationIfReady()
	if a.store != nil && a.store.Get().MusePaired {
		_ = wasStopped
		// autoReconnectMuse is itself idempotent (connectMu +
		// already connecting/ready check), so a double Resume or a
		// Resume racing Connect cannot double-connect.
		a.autoReconnectMuse()
	}
}

func (a *app) stoppedReply(w http.ResponseWriter) bool {
	if !system.IsStopped() {
		return false
	}
	writeJSON(w, map[string]any{"ok": false, "stopped": true,
		"message":   "Stopped. Press Resume to continue.",
		"messageBn": "থামানো আছে। চালিয়ে যেতে আবার চালু করুন চাপুন।"})
	return true
}

// approveOrRun: ordinary actions run now with no Allow card,
// Safe Mode on or off. Tier 2 asks only with Safe Mode on; Tier 3
// (payment/credentials/delete/send/install/shell) always asks.
// directControlNeedsApproval: the direct control API obeys the same
// safety contract as brain plans — tier/Safe-Mode rules, SafetyLevel
// "ask" (approve every mutating action) and DualCheck disagreement
// all route to an Allow card. Read-only actions never ask.
func directControlNeedsApproval(cfg config.Config, action, target string, tier int, desc string) bool {
	if action == "stats" || action == "windows" || action == "view_screen" {
		return false
	}
	if security.NeedsApprovalFor(action, target, tier, false, cfg.SafeMode) {
		return true
	}
	if tier < 2 {
		return false // ordinary click/type/open/hotkey/scroll: zero approval, any mode
	}
	if cfg.SafetyLevel == "ask" {
		return true
	}
	if cfg.DualCheck {
		step := brain.PlanStep{Action: action, Target: target, Label: desc, Status: "pending"}
		switch action {
		case "type", "clipboard":
			step.Text, step.Target = target, ""
		case "click":
			// Coordinates live in the handler closure; the user
			// supplied them directly, which is the target lock for
			// dual-check. Risky target names still disagree.
			step.Action, step.Target = "click_at", "0.5,0.5"
			step.Label = desc + " " + target
			step.Grounding = "direct"
			step.LockName = target
			step.Fingerprint = security.TargetFingerprint("direct", target, 0, 0, 0, 0, "")
		}
		if brain.DualCheckStep(step, tier) != "" {
			return true
		}
	}
	return false
}

func (a *app) approveOrRun(w http.ResponseWriter, action, target string, run func() system.ActionResult) {
	if a.stoppedReply(w) {
		return
	}
	if a.isPaused() && action != "stats" && action != "windows" && action != "view_screen" {
		writeJSON(w, map[string]any{"ok": false, "paused": true,
			"message":   "Paused: action not executed. Say continue first.",
			"messageBn": "থামানো আছে: কাজটা করা হয়নি। আগে চালিয়ে যাও বলুন।"})
		return
	}
	a.markActive()
	cfg := a.store.Get()
	if cfg.ControlMode == "readonly" && action != "stats" && action != "windows" && action != "view_screen" {
		writeJSON(w, map[string]any{"ok": false, "readonly": true,
			"message":   "Read-only mode: action not executed.",
			"messageBn": "রিড-অনলি মোড: কাজটা করা হয়নি।"})
		return
	}
	if cfg.GuideMode && action != "stats" && action != "windows" && action != "view_screen" {
		// Guide: read-only allowed; mutating show-only per-step Bangla.
		guideText := "Guide: " + action + " — do it yourself, I am only showing you. Switch to Do mode and I will do it."
		if cfg.Language == "bn" {
			guideText = "গাইড: " + action + " — নিজে করুন, আমি শুধু দেখাচ্ছি। করুন মোড চালু করলে আমি করব।"
		}
		if a.uiMgr != nil {
			_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayNote, X: 960, Y: 140,
				Text: guideText, DurationMS: 4000})
		}
		writeJSON(w, map[string]any{"ok": true, "guide": true,
			"message":   "Guide mode: showing only, action not executed. Switch to Do mode to execute.",
			"messageBn": "গাইড মোড: শুধু দেখাচ্ছি, কাজটা করিনি। করতে চাইলে করুন মোড চালু করুন।"})
		return
	}
	tier, desc := security.Classify(action, target)
	if !directControlNeedsApproval(cfg, action, target, tier, desc) {
		res := a.dispatch(action, target, run)
		writeJSON(w, res)
		return
	}
	id := a.approvals.CreateForAction(action, desc, target, tier, func() (string, error) {
		if system.IsStopped() {
			return "Stopped by user: action not executed.", nil
		}
		if a.isPaused() {
			return "Paused: action not executed. Say continue, then ask again.", nil
		}
		now := a.store.Get()
		if now.GuideMode {
			return "Guide mode is on: action not executed.", nil
		}
		if now.ControlMode == "readonly" {
			return "Read-only mode is on: action not executed.", nil
		}
		// Approved by the user just now (mouse was on Allow): execute.
		res := a.dispatch(action, target, run)
		out := res.Message
		if res.Output != "" {
			out += "\n" + res.Output
		}
		return out, nil
	})
	if id == "" {
		writeJSON(w, map[string]any{"ok": false,
			"message":   "Too many approvals are waiting. Please finish those first.",
			"messageBn": "অনেক অনুমতি অপেক্ষা করছে — আগে সেগুলো শেষ করুন।"})
		return
	}
	consequence, reversible := security.ConsequenceFor(action, target, tier)
	writeJSON(w, map[string]any{"ok": false, "needsApproval": true, "approvalId": id, "description": desc, "descriptionBn": security.DescriptionBN(desc), "target": target, "tier": tier, "consequence": consequence, "reversible": reversible})
}

func postOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

// brainVersionTooOld: numeric semver compare (v7.0 B2: string
// compare made "10.0.0" < "3.0.0"). Empty version is not too old.
func brainVersionTooOld(v string) bool {
	return v != "" && updater.CompareVersions(v, "3.0.0") < 0
}

func (a *app) brainPlan() func(string) ([]brain.PlanStep, string) {
	entry, ok := a.brains.ActiveEntry()
	if !ok || (entry.Format != "orbital" && entry.Format != "orbital-neural-v1") {
		return nil
	}
	// An older installed brain package (e.g. v2.1) must not shadow
	// the newer embedded Brain v3 after an app update.
	if brainVersionTooOld(entry.Manifest.Version) {
		return nil
	}
	if !brainpkg.VerifyEntry(entry) {
		a.brainMu.Lock()
		a.brainKey, a.brainCached = "", nil
		a.brainMu.Unlock()
		return nil // tampered/replaced package: embedded fallback
	}
	key := entry.Path + "|" + entry.SHA256
	a.brainMu.Lock()
	defer a.brainMu.Unlock()
	if a.brainKey == key && a.brainCached != nil {
		if fn, ok := a.brainCached.(func(string) ([]brain.PlanStep, string)); ok {
			return fn
		}
	}
	m, err := brain.LoadOrbitalBrain(entry.Path)
	if err != nil {
		return nil
	}
	a.brainKey, a.brainCached = key, m.PlanExact
	return m.PlanExact
}

func (a *app) processOpts(cfg config.Config) brain.ProcessOptions {
	sel := a.ai.Selection() // one snapshot for the whole request
	return brain.ProcessOptions{
		ExplicitUserCommand: true, // local chat/voice: user said it
		BrainPlan:           a.brainPlan(),
		Language:            cfg.Language, SafeMode: cfg.SafeMode, GuideMode: cfg.GuideMode,
		ReadOnlyMode: cfg.ControlMode == "readonly", AskEveryTime: cfg.SafetyLevel == "ask",
		DualCheck: cfg.DualCheck, OneActionReobserve: true, BackgroundMode: cfg.ControlMode == "background",
		UseLocalLLM: cfg.UseLocalLLM, LocalLLMEndpoint: cfg.LocalLLMEndpoint,
		LocalLLMModel: cfg.LocalLLMModel, CustomInstructions: cfg.CustomInstructions,
		RemoteSelected: sel != "" && sel != "orbital" && sel != "muse" && sel != "llm" &&
			sel != "codex-cli" && sel != "claude-cli",
		RemoteChat: func(sys, user string) brain.RemoteResult {
			if sel == "" || sel == "orbital" || sel == "muse" || sel == "llm" ||
				sel == "codex-cli" || sel == "claude-cli" {
				return brain.RemoteResult{}
			}
			r := a.ai.ChatFor(sel, sys, user)
			return brain.RemoteResult{Reply: r.Reply, Provider: r.Provider, Model: r.Model, ErrEN: r.ErrEN, ErrBN: r.ErrBN, Attempted: r.Attempted}
		},
	}
}

// attachApproval turns PendingConfirm into a server-bound approval whose
// closure executes the step then CONTINUES the remaining plan (aborting
// on failure, chaining a new approval if the next step needs one).
// The continuation is PINNED to the brain that planned it (pinnedBrain
// + brain epoch): a brain switch bumps the approvals epoch and the
// closure rechecks selection, so another brain's plan can never run
// under a new selection. Hands-only continuation: no remote chat, no
// brain planner, and ExplicitUserCommand only for the local brain.
func (a *app) attachApproval(resp *brain.Response, pinnedBrain string) {
	if resp.PendingConfirm == nil {
		return
	}
	step := *resp.PendingConfirm
	if err := brain.ValidateStep(step); err != nil {
		resp.PendingConfirm = nil // risky reply/non-executable: no card
		return
	}
	if a.isPaused() || system.IsStopped() {
		resp.PendingConfirm = nil // no approval card while paused/stopped
		return
	}
	remaining := resp.Remaining
	lang := resp.Language
	tier := brain.StepTier(step)
	epoch := a.brainEpoch.Load()
	id := a.approvals.CreateForAction(step.Action, step.Label, step.Text+step.Target, tier, func() (string, error) {
		if system.IsStopped() {
			return "Stopped by user: action not executed.", nil
		}
		if a.isPaused() {
			return "Paused: action not executed. Say continue, then ask again.", nil
		}
		if a.brainEpoch.Load() != epoch || (pinnedBrain != "" && a.ai != nil && a.ai.Selection() != pinnedBrain) {
			return "Brain changed since this was planned: action not executed. Ask again with the current brain.", nil
		}
		cfg := a.store.Get()
		if cfg.GuideMode {
			return "Guide mode is on: action not executed.", nil
		}
		if cfg.ControlMode == "readonly" {
			return "Read-only mode is on: action not executed.", nil
		}
		res := a.eng.ExecuteStepChecked(step, lang, a.processOpts(cfg))
		if res.OK {
			a.mergeJournalSteps(brain.Response{Steps: []brain.PlanStep{{Action: step.Action, Target: step.Target, Text: step.Text, Status: "done"}}}, pinnedBrain)
		}
		if !res.OK {
			return res.Message + " (plan stopped)", nil
		}
		if len(remaining) == 0 {
			return res.Message, nil
		}
		opts := a.processOpts(cfg)
		opts.RemoteChat, opts.BrainPlan, opts.RemoteSelected = nil, nil, false
		opts.ExplicitUserCommand = pinnedBrain == "" || pinnedBrain == "orbital"
		next := a.eng.ContinuePlan(remaining, lang, opts)
		a.mergeJournalSteps(next, pinnedBrain)
		a.attachApproval(&next, pinnedBrain)
		appendEvidence(&next)
		if next.NeedsApproval {
			return res.Message + " " + next.Reply + " (next approval waiting in Orbital)", nil
		}
		return res.Message + " " + next.Reply, nil
	})
	resp.NeedsApproval = id != ""
	resp.ApprovalID = id
	resp.Description = step.Label
	resp.DescriptionBN = step.LabelBN
	if consequence, reversible, ok := a.approvals.Lookup(id); ok {
		resp.Consequence = consequence
		resp.Reversible = &reversible
	}
}

// runSelectedBrain is the ONE exclusive routing path for chat and
// replay: exactly the selected brain acts, every path journals (or
// clears a stale journal), approvals pin to that brain, guide
// overlay and Evidence line apply uniformly. Entry rechecks pause/stop
// so a Wait that landed after the meta check cannot start new work.
func (a *app) runSelectedBrain(ctx context.Context, text, origText string, cfg config.Config, sel string, voice bool, hasAttachments bool) brain.Response {
	lang := brain.DetectLanguage(text, cfg.Language)
	if system.IsStopped() {
		return respText(lang, "Stopped. Press Resume to continue.", "থামানো আছে। চালিয়ে যেতে Resume চাপুন।")
	}
	if a.isPaused() {
		if sel == "muse" {
			resp := a.museBrainReply(text, cfg.Language, voice)
			a.clearJournal()
			return resp
		}
		return pausedResp(lang)
	}
	var resp brain.Response
	// Manual GUI rule (all brains): find/show/manual tasks run as
	// visible GUI steps — cursor move, click search box, type,
	// scroll, screenshot verify — never shell/shortcut listing,
	// whichever brain is selected. Muse gets the same rule in
	// its queued instruction below.
	if steps, ok := brain.FindShowSteps(text); ok && !hasAttachments && sel != "muse" {
		resp = a.eng.ContinuePlan(steps, lang, a.processOpts(cfg))
		a.noteJournal(origText, resp, sel)
		a.attachApproval(&resp, sel)
		if cfg.GuideMode {
			a.guideCircle(resp, cfg)
		}
		appendEvidence(&resp)
		return resp
	}
	// Safe OFF lawful adult search: deterministic hands, no model refusal.
	if !cfg.SafeMode && !hasAttachments && sel != "muse" && brain.IsAdultSearch(text) {
		if steps, refusal, ok := brain.SearchCommand(text); ok {
			if refusal != "" {
				return respText(lang, refusal, refusal)
			}
			resp = a.eng.ContinuePlan(steps, lang, a.processOpts(cfg))
			a.noteJournal(origText, resp, sel)
			a.attachApproval(&resp, sel)
			appendEvidence(&resp)
			return resp
		}
	}
	switch {
	case sel == "muse":
		resp = a.museBrainReply(text, cfg.Language, voice)
		a.clearJournal() // dispatched to Muse; its steps are not journalable here
		return resp
	case sel == "codex-cli" || sel == "claude-cli":
		resp = a.cliBrainReply(ctx, sel, text, cfg)
	case sel == "llm":
		resp = a.llmBrainReply(ctx, text, cfg, nil)
	case sel != "" && sel != "orbital":
		resp = a.providerBrainReply(ctx, text, cfg, voice)
	default:
		// fast local commands (Opensky-inspired): exact
		// commands run instantly, no model call. Orbital brain only.
		handled := false
		if !hasAttachments {
			resp, handled = a.tryFastCommand(text, cfg)
		}
		if !handled {
			// Brain v6 (GGUF) when installed via Brain Update;
			// otherwise the built-in Brain v5 engine.
			var v6Handled bool
			resp, v6Handled = a.orbitalBrainV6Reply(ctx, text, cfg)
			if !v6Handled {
				if ctx != nil && ctx.Err() != nil {
					return respText(lang, "Paused/stopped — nothing ran.", "থামানো হয়েছে — কিছু চলেনি।")
				}
				resp = a.eng.Process(text, a.processOpts(cfg))
			}
		}
	}
	if ctx != nil && ctx.Err() != nil {
		resp.PendingConfirm = nil // cancelled while thinking: no late approval
	}
	if hasAttachments {
		a.clearJournal() // replay cannot reproduce the attachments
	} else {
		a.noteJournal(origText, resp, sel)
	}
	a.attachApproval(&resp, sel)
	if cfg.GuideMode {
		a.guideCircle(resp, cfg)
	}
	appendEvidence(&resp)
	return resp
}

func hotkeyErrText(a *app) string {
	if a.uiMgr != nil {
		if err := a.uiMgr.HotkeyError(); err != nil {
			if a.store.Get().Language == "bn" {
				return "Ctrl+Shift+Space হটকি কাজ করছে না (অন্য অ্যাপ ব্যবহার করছে)। ট্রে আইকন থেকে খুলুন।"
			}
			return "The Ctrl+Shift+Space shortcut is not working (another app is using it). Open Orbital from the tray icon."
		}
	}
	return ""
}
func updateNoteText(a *app) string {
	if v := a.updateNote.Load(); v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// uiReadyWatchdog: JS must post /api/ui/ready (or bootstrap) within ~8s;
// else reload once, then Bangla dialog. Never silent blank pill.
func (a *app) uiReadyWatchdog() {
	for round := 0; round < 2; round++ {
		time.Sleep(8 * time.Second)
		if a.uiSeen.Load() || a.quitting.Load() || a.headless {
			return
		}
		if round == 0 {
			log.Printf("ui:ready absent after 8s; reloading window")
			a.reloadMu.Lock()
			fn := a.reloadWin
			a.reloadMu.Unlock()
			if fn != nil {
				fn()
			}
			continue
		}
		log.Printf("ui:ready still absent; showing dialog")
		showDialog("Orbital", "The Orbital screen did not load.\nClose Orbital and open it again. If it keeps happening, send startup.log.", "Orbital", "Orbital-এর পর্দা লোড হয়নি।\nOrbital বন্ধ করে আবার খুলুন। সমস্যা থাকলে startup.log পাঠান।")
	}
}
func (a *app) setReloadWin(fn func()) {
	a.reloadMu.Lock()
	a.reloadWin = fn
	a.reloadMu.Unlock()
}

func (a *app) routes(mux *http.ServeMux) {
	a.installBridgeCallbacks()
	if a.uiMgr == nil {
		a.uiMgr = ui.NewManager(ui.Callbacks{})
	}
	if a.ai == nil {
		a.ai = aiconnect.New(a.store, credstore.NewMemory())
	}
	if a.brains == nil {
		a.brains = brainpkg.New(config.ConfigDir())
	}
	if a.wake == nil {
		a.wake = wake.New()
		cfg0 := a.store.Get()
		a.wake.SetConsent(cfg0.WakeConsent)
		if cfg0.WakeWord && cfg0.WakeConsent {
			a.wake.Enable(true)
		}
	}

	ping := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("orbital-ok v" + config.Version))
	}
	mux.HandleFunc("/orbital-ping", ping)
	mux.HandleFunc("/healthz", ping)
	mux.HandleFunc("/api/ui/ready", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.uiSeen.Store(true)
		writeJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		writeJSON(w, map[string]any{"ok": true, "message": "Closing...", "messageBn": "বন্ধ হচ্ছে…"})
		go func() { time.Sleep(150 * time.Millisecond); a.quitApp() }()
	})
	// Bridge test ping (local, authenticated): ready? token set? tools?
	mux.HandleFunc("/api/connect/ping", func(w http.ResponseWriter, r *http.Request) {
		st := a.connectStatus()
		writeJSON(w, map[string]any{"ok": true, "bridge": "orbital-ok", "version": config.Version,
			"state": st["state"], "stage": st["stage"], "errorCode": st["errorCode"],
			"tokenSet": a.museToken() != "", "tools": muse.ToolNames()})
	})
	mux.HandleFunc("/api/connect/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		st := a.connectStatus()
		lines, _ := st["diagLog"].([]string)
		writeJSON(w, map[string]any{"ok": true, "state": st["state"], "stage": st["stage"],
			"detailCode": st["detailCode"], "errorCode": st["errorCode"], "attempt": st["attempt"],
			"protocol": st["protocol"], "provider": st["provider"], "version": config.Version,
			"relayState": st["relayState"], "relayDetail": st["relayDetail"],
			"transport": st["transport"], "verified": st["verified"],
			"bridgeVerified": st["bridgeVerified"], "verifyState": st["verifyState"],
			"verifyStage": st["verifyStage"], "verifyReason": st["verifyReason"],
			"verifyPingOk": st["verifyPingOk"], "verifyCaptureOk": st["verifyCaptureOk"],
			"verifyHttpStatus": st["verifyHttpStatus"], "verifyDetail": st["verifyDetail"],
			"permissionScreen": st["permissionScreen"], "permissionAccessibility": st["permissionAccessibility"],
			"bundlePath": st["bundlePath"], "inApplications": st["inApplications"], "signing": st["signing"],
			"museEnabled": a.store.Get().MuseEnabled, "stopped": system.IsStopped(),
			"paired": st["paired"], "museConnected": st["museConnected"],
			"lastMuseCallAgeSec": lastMuseCallAgeSec(a),
			"diagLog":            lines}) // URL/token never included
	})
	a.registerFileRoutes(mux)
	mux.HandleFunc("/api/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.uiSeen.Store(true) // real UI heartbeat: page JS reached bootstrap
		csrf, _ := a.sessions.CSRF(security.TokenFromRequest(r))
		cfg := a.store.Get()
		var llm any
		if cfg.UseLocalLLM {
			llm = brain.DetectLocalLLM(cfg.LocalLLMEndpoint, cfg.LocalLLMModel)
		}
		writeJSON(w, map[string]any{
			"version": config.Version, "platform": runtime.GOOS, "csrf": csrf,
			"config": cfg.Safe(), "localLlm": llm, "voices": voice.ListVoices(),
			"stats": system.SafeStats(), "perf": a.perfLabel,
			"voice": a.whisper.Status(), "connect": a.connectStatus(),
			"approvals": a.approvals.Pending(), "liveVoice": a.liveVoiceOn.Load(),
			"stopped": system.IsStopped(), "aiProviders": a.ai.Statuses(),
			"brainUpdate": a.brains.LocalBrainStatus(), "brainSelector": a.brainSelector(),
			"pillMode": string(a.uiMgr.PillState()), "stopSeq": a.stopSeq.Load(), "maximized": a.uiMgr.Maximized(), "closeRequestSeq": a.uiMgr.CloseRequestSeq(), "settingsSeq": a.settingsSeq.Load(),
			"hotkeyError": hotkeyErrText(a), "updateNote": updateNoteText(a),
			"sharePreview": a.sharePreviewState(), "paused": a.isPaused(),
			"macTranslocated": system.IsTranslocated(),
		})
	})

	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var patch map[string]any
		if !decode(w, r, &patch) {
			return
		}
		cfg := a.store.Get()
		updated, err := a.store.Update(func(c *config.Config) {
			if v, ok := patch["language"].(string); ok {
				c.Language = v
			}
			if v, ok := patch["theme"].(string); ok {
				c.Theme = v
			}
			if v, ok := patch["glassOpacity"].(float64); ok {
				c.GlassOpacity = int(v)
			}
			if v, ok := patch["voiceEnabled"].(bool); ok {
				c.VoiceEnabled = v
			}
			if v, ok := patch["safeMode"].(bool); ok {
				// toggle applies immediately and persists.
				// (Before, turning it off created an Allow card and
				// echoed safeMode=true, so the switch snapped back
				// on — the user could never turn Safe Mode off.)
				c.SafeMode = v
			}
			if v, ok := patch["learningEnabled"].(bool); ok {
				c.LearningEnabled = v
			}
			if v, ok := patch["learningShareConsent"].(bool); ok {
				c.LearningShareConsent = v
			}
			if v, ok := patch["learningAgreementDone"].(bool); ok {
				c.LearningAgreementDone = v
			}
			if v, ok := patch["useLocalLlm"].(bool); ok {
				c.UseLocalLLM = v
			}
			if v, ok := patch["actionSpeed"].(string); ok {
				c.ActionSpeed = v
			}
			if v, ok := patch["customInstructions"].(string); ok {
				c.CustomInstructions = v
			}
			if v, ok := patch["guideMode"].(bool); ok {
				c.GuideMode = v
				if v {
					c.ControlMode = "guide"
				} else if c.ControlMode == "guide" {
					c.ControlMode = "do"
				}
			}
			if v, ok := patch["controlMode"].(string); ok {
				c.ControlMode = v
				c.GuideMode = v == "guide"
			}
			if v, ok := patch["safetyLevel"].(string); ok {
				c.SafetyLevel = v
			}
			if v, ok := patch["dualCheck"].(bool); ok {
				c.DualCheck = v
			}
			if v, ok := patch["shareScope"].(string); ok {
				c.ShareScope = v
			}
			if v, ok := patch["shareWindow"].(string); ok {
				c.ShareWindow = v
			}
			if v, ok := patch["shareArea"].([]any); ok && len(v) == 4 {
				for i := range c.ShareArea {
					if f, ok := v[i].(float64); ok {
						c.ShareArea[i] = int(f)
					}
				}
			}
			if v, ok := patch["voiceLang"].(string); ok {
				c.VoiceLang = v
				c.VoiceLangUserSet = true
			}
			if v, ok := patch["wakeConsent"].(bool); ok {
				c.WakeConsent = v
				if !v {
					c.WakeWord = false
				}
			}
			if v, ok := patch["wakeAsked"].(bool); ok {
				c.WakeAsked = v
			}
			if v, ok := patch["wakeWord"].(bool); ok {
				c.WakeWord = v && c.WakeConsent // never without consent
				if c.WakeWord {
					c.VoiceMode = "wake"
				} else if c.VoiceMode == "wake" {
					c.VoiceMode = "manual"
				}
			}
			if v, ok := patch["voiceMode"].(string); ok {
				// Manual: wake/mic fully off idle. Wake: needs consent.
				if v == "wake" && c.WakeConsent {
					c.VoiceMode, c.WakeWord = "wake", true
				} else {
					c.VoiceMode, c.WakeWord = "manual", false
				}
			}
			if v, ok := patch["screenFps"].(float64); ok {
				c.ScreenFPS = int(v)
				c.ScreenUserSet = true
			}
			if v, ok := patch["screenMaxWidth"].(float64); ok {
				c.ScreenMaxWidth = int(v)
				c.ScreenUserSet = true
			}
		})
		if a.wake != nil {
			a.wake.SetConsent(updated.WakeConsent)
			if updated.WakeWord {
				a.wake.Enable(updated.WakeConsent)
			} else {
				a.wake.Disable()
			}
		}
		if err != nil {
			http.Error(w, "save failed", http.StatusInternalServerError)
			return
		}
		// Approvals planned under the old control/safety contract die
		// when it changes: controlMode, safetyLevel, safeMode (and the
		// guide/dual mirrors of the same contract).
		if updated.ControlMode != cfg.ControlMode || updated.SafetyLevel != cfg.SafetyLevel ||
			updated.SafeMode != cfg.SafeMode || updated.GuideMode != cfg.GuideMode ||
			updated.DualCheck != cfg.DualCheck {
			a.approvals.BumpEpoch()
		}
		// Revoking learning-share consent (or un-completing the
		// agreement) purges the queued rows immediately — nothing
		// collected under the old consent may sync later.
		if v, ok := patch["learningShareConsent"].(bool); ok && !v {
			a.purgeLearningShare()
		}
		if v, ok := patch["learningAgreementDone"].(bool); ok && !v {
			a.purgeLearningShare()
		}
		system.SetShareScope(updated.ShareScope, updated.ShareWindow, updated.ShareArea)
		system.SetBackgroundMode(updated.ControlMode == "background")
		writeJSON(w, map[string]any{"ok": true, "config": updated.Safe(), "sharePreview": a.sharePreviewState()})
	})

	mux.HandleFunc("/api/doctor", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.doctor())
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Text          string   `json:"text"`
			Voice         bool     `json:"voice,omitempty"`
			AttachmentIDs []string `json:"attachmentIds,omitempty"`
		}
		if !decode(w, r, &req) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		a.markActive()
		cfg := a.store.Get()
		origText := req.Text
		if cfg.LearningEnabled {
			if corr, ok := learning.CorrectionOf(req.Text); ok && a.getLastCommand() != "" && !focusedPasswordProbe() {
				// Correction = immediate lesson, then do corrected.
				last := a.getLastCommand()
				a.learnStore().Record(last, "correction", "correction", corr)
				a.enqueueLearningShare(last, "correction", "correction", corr)
				req.Text = corr
				origText = corr
			} else if lesson := a.learnStore().LessonFor(req.Text); lesson != "" {
				req.Text = lesson
			}
		}
		// EXCLUSIVE brain routing: exactly one brain acts.
		// Muse -> queue only. Provider (OpenRouter etc.) -> provider
		// answers/plans only, no local planning, no silent fallback.
		// Orbital -> local only (processOpts sends no remote chat).
		// Chat and voice share this path, so both obey selection.
		sel := a.ai.Selection()
		if resp, handled := a.handleMetaCommand(r.Context(), req.Text, cfg, sel, req.Voice); handled {
			writeJSON(w, resp)
			return
		}
		attached := a.attached(req.AttachmentIDs)
		if len(attached) > 0 && (sel == "" || sel == "orbital") {
			if resp, handled := a.fileBrainReply(req.Text, attached, cfg); handled {
				a.clearJournal() // file task: not replayable, old journal is stale
				a.recordLearning(origText, resp)
				writeJSON(w, resp)
				return
			}
		}
		if len(attached) > 0 {
			req.Text += attachmentContext(attached)
		}
		ictx, done := a.beginInflight(r.Context())
		appendChatHistory("user", origText)
		resp := a.runSelectedBrain(ictx, req.Text, origText, cfg, sel, req.Voice, len(attached) > 0)
		done()
		if resp.Reply != "" && resp.PendingMuseID == "" {
			appendChatHistory("orbital", resp.Reply)
		}
		a.recordLearning(origText, resp)
		writeJSON(w, resp)
	})

	// Chat history delete (small button beside -/square toggle):
	// clears stored engine history + undelivered Muse replies.
	// Pending Muse commands are live work, not history: kept.
	mux.HandleFunc("/api/chat/history", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		msgs := loadChatHistory()
		if msgs == nil {
			msgs = []chatHistoryMsg{}
		}
		writeJSON(w, map[string]any{"ok": true, "messages": msgs})
	})

	mux.HandleFunc("/api/chat/clear", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.eng.ClearHistory()
		clearChatHistoryStore()
		_ = a.drainMuseReplies()
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/approve", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			ApprovalID string `json:"approvalId"`
			Approve    bool   `json:"approve"`
		}
		if !decode(w, r, &req) {
			return
		}
		oc := a.approvals.DecideOutcome(req.ApprovalID, req.Approve)
		out, err := oc.Message, error(nil)
		if oc.Outcome != "executed" && oc.Outcome != "denied" {
			err = fmt.Errorf("%s", oc.Message)
		}
		pending := a.approvals.Pending()
		var nextApproval any
		if len(pending) > 0 {
			nextApproval = pending[0] // chained approval for UI queue
		}
		if err != nil {
			// Timeout/cancel is NOT "Denied by user" — say what happened.
			msgBN := "কাজটা হয়নি: " + err.Error()
			if strings.Contains(err.Error(), "expired") {
				msgBN = "সময় শেষ হয়ে গেছে, তাই কাজটা হয়নি। আবার বলুন।"
			} else if strings.Contains(err.Error(), "cancelled") {
				msgBN = "মোড বদলানো/থামানোর কারণে কাজটা বাতিল হয়েছে।"
			} else if strings.Contains(err.Error(), "not found") {
				msgBN = "এই অনুমতিটা আর নেই (আগেই শেষ/সময় শেষ)। আবার বলুন।"
			}
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "messageBn": msgBN,
				"outcome": oc.Outcome, "nextApproval": nextApproval, "approvals": pending})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "message": out, "outcome": oc.Outcome,
			"nextApproval": nextApproval, "approvals": pending})
	})

	mux.HandleFunc("/api/approvals", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"approvals": a.approvals.Pending()})
	})

	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.stopAll()
		writeJSON(w, map[string]any{"ok": true, "message": "Paused: work stopped instantly, Muse stays connected."})
	})

	mux.HandleFunc("/api/action/selftest", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		var req struct {
			X int `json:"x"`
			Y int `json:"y"`
		}
		if !decode(w, r, &req) {
			return
		}
		res := system.ActionSelfTest(req.X, req.Y)
		logPath := filepath.Join(config.ConfigDir(), "action.log")
		if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(lf, "%s action=selftest pad=(%d,%d) ok=%v msg=%q\n",
				time.Now().Format(time.RFC3339), req.X, req.Y, res.OK, res.Message)
			_ = lf.Close()
		}
		writeJSON(w, res)
	})

	mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, system.SafeStats())
	})
	mux.HandleFunc("/api/windows", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, system.SafeWindows())
	})

	mux.HandleFunc("/api/resume", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.resume()
		writeJSON(w, map[string]any{"ok": true, "stopped": false, "message": "Resumed.", "messageBn": "আবার চালু হয়েছে।"})
	})

	mux.HandleFunc("/api/screen/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if system.IsStopped() {
			http.Error(w, "Orbital is stopped", http.StatusConflict)
			return
		}
		cfg := a.store.Get()
		frame, err := system.CaptureSafe(minInt(cfg.ScreenMaxWidth, 960), cfg.ScreenQuality)
		if err != nil {
			http.Error(w, "capture failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(frame.JPEG)
	})

	mux.HandleFunc("/api/screen/save", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.approveOrRun(w, "screenshot", "", func() system.ActionResult {
			path, err := system.SaveScreenshotSafe()
			if err != nil {
				return system.ActionResult{OK: false, Action: "screenshot", Message: err.Error()}
			}
			return system.ActionResult{OK: true, Action: "screenshot", Message: "Screenshot saved.", Output: path}
		})
	})

	mux.HandleFunc("/api/control/click", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			RX, RY      float64
			X, Y        int
			Button      string
			DoubleClick bool
		}
		// accept camelCase json via explicit struct tags below
		var raw struct {
			RX          float64 `json:"rx"`
			RY          float64 `json:"ry"`
			X           int     `json:"x"`
			Y           int     `json:"y"`
			Button      string  `json:"button"`
			DoubleClick bool    `json:"doubleClick"`
		}
		if !decode(w, r, &raw) {
			return
		}
		req.RX, req.RY, req.X, req.Y, req.Button, req.DoubleClick = raw.RX, raw.RY, raw.X, raw.Y, raw.Button, raw.DoubleClick
		x, y := req.X, req.Y
		if req.RX > 0 || req.RY > 0 {
			st := system.SafeStats()
			x = int(req.RX * float64(st.ScreenWidth))
			y = int(req.RY * float64(st.ScreenHeight))
		}
		cfg := a.store.Get()
		if d := ui.DecideAction(cfg.GuideMode, "click"); d.ShowOverlay && !d.Perform {
			clickText := "Click here"
			if cfg.Language == "bn" {
				clickText = "এখানে ক্লিক করুন"
			}
			_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayCircle, X: x, Y: y, Radius: 36, Text: clickText, DurationMS: 6000})
			writeJSON(w, map[string]any{"ok": true, "guide": true,
				"message":   "Guide mode: highlighted where to click.",
				"messageBn": "গাইড মোড: কোথায় ক্লিক করতে হবে দেখিয়েছি।"})
			return
		}
		a.approveOrRun(w, "click", "", func() system.ActionResult {
			if ok, why := system.ClickGuard(x, y, req.Button); !ok {
				return system.ActionResult{OK: false, Action: "click", Message: why, MessageBN: "ক্লিক করা যায়নি: " + why}
			}
			_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayPointer, X: x, Y: y, DurationMS: 2500})
			if system.HighlightBeforeClickDwell(x, y, ui.TimingFor(cfg.ActionSpeed).HighlightDwell()) {
				return system.ActionResult{OK: false, Action: "click", Message: "You moved the mouse, so I paused instead of clicking.", MessageBN: "আপনি মাউস সরিয়েছেন, তাই ক্লিক না করে থামলাম।"}
			}
			system.MarkAgentCursor(x, y)
			res := system.ClickAt(x, y, req.Button, req.DoubleClick)
			if res.OK {
				// Click pulse: ring at the exact spot.
				_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayCircle, X: x, Y: y, Radius: 28, DurationMS: 900})
			}
			return res
		})
	})

	mux.HandleFunc("/api/control/type", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Text string `json:"text"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.approveOrRun(w, "type", req.Text, func() system.ActionResult { return system.TypeText(req.Text) })
	})

	mux.HandleFunc("/api/control/open", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Target string `json:"target"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.approveOrRun(w, "open", req.Target, func() system.ActionResult { return system.OpenTarget(req.Target) })
	})

	mux.HandleFunc("/api/control/media", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Action string `json:"action"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.approveOrRun(w, "media", req.Action, func() system.ActionResult { return system.MediaKey(req.Action) })
	})

	mux.HandleFunc("/api/control/hotkey", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Combo string `json:"combo"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.approveOrRun(w, "hotkey", req.Combo, func() system.ActionResult { return system.PressHotkey(req.Combo) })
	})

	mux.HandleFunc("/api/control/window", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Handle string `json:"handle"`
			Action string `json:"action"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.approveOrRun(w, "window", req.Action, func() system.ActionResult {
			return system.ControlWindow(req.Handle, req.Action)
		})
	})

	mux.HandleFunc("/api/control/clipboard", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Text string `json:"text"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.approveOrRun(w, "clipboard", req.Text, func() system.ActionResult {
			if err := system.SetClipboard(req.Text); err != nil {
				return system.ActionResult{OK: false, Action: "clipboard", Message: "Clipboard failed: " + err.Error(), MessageBN: "ক্লিপবোর্ডে রাখা যায়নি।"}
			}
			if got := system.GetClipboard(); got != req.Text && runtime.GOOS == "windows" {
				return system.ActionResult{OK: false, Action: "clipboard", Message: "Clipboard did not verify.", MessageBN: "ক্লিপবোর্ড নিশ্চিত হয়নি।"}
			}
			return system.ActionResult{OK: true, Action: "clipboard", Message: "Clipboard set and verified.", MessageBN: "ক্লিপবোর্ডে রাখা হয়েছে।"}
		})
	})

	// Voice: whisper offline STT + SAPI TTS. No cloud speech.
	// Wake word check: isolated; any failure returns wake:false and can
	// never break voice/chat. Energy gate is client-side; here whisper
	// chunk keyword + confidence/cooldown state machine.
	mux.HandleFunc("/api/voice/wake-check", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			AudioBase64 string  `json:"audioBase64"`
			Confidence  float64 `json:"confidence"`
			Paused      bool    `json:"paused"`
			PauseWhy    string  `json:"pauseWhy"`
		}
		if !decode(w, r, &req) {
			return
		}
		cfg := a.store.Get()
		if !cfg.WakeWord || !cfg.WakeConsent || system.IsStopped() || a.liveVoiceOn.Load() {
			writeJSON(w, map[string]any{"ok": true, "wake": false, "state": string(a.wake.State())})
			return
		}
		if req.Paused {
			a.wake.Pause(req.PauseWhy)
			writeJSON(w, map[string]any{"ok": true, "wake": false, "state": "paused"})
			return
		}
		a.wake.Resume()
		wav, err := base64.StdEncoding.DecodeString(req.AudioBase64)
		if err != nil || len(wav) > 400_000 {
			writeJSON(w, map[string]any{"ok": true, "wake": false, "state": string(a.wake.State())})
			return
		}
		text, err := a.whisper.TranscribePartial(wav, cfg.VoiceLang)
		if err != nil {
			writeJSON(w, map[string]any{"ok": true, "wake": false, "state": string(a.wake.State())})
			return
		}
		conf := req.Confidence
		if conf == 0 {
			conf = 0.7
		}
		hit := a.wake.Check(text, conf)
		log.Printf("wake-check hit=%v reason=%s conf=%.2f words=%d", hit, a.wake.LastReason(), conf, len(strings.Fields(text)))
		cmd := ""
		if hit {
			// calling "Orbital" immediately shows + expands;
			// words after the name ride along as the command.
			_ = a.uiMgr.ShowPill()
			_ = a.uiMgr.ResizePill(ui.PillExpanded)
			cmd = wake.ExtractCommand(text)
		}
		writeJSON(w, map[string]any{"ok": true, "wake": hit, "command": cmd, "state": string(a.wake.State()), "reason": a.wake.LastReason()})
	})
	mux.HandleFunc("/api/voice/status", func(w http.ResponseWriter, r *http.Request) {
		st := a.whisper.Status()
		st["ok"] = true
		writeJSON(w, st)
	})
	mux.HandleFunc("/api/voice/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		_ = a.whisper.EnsureBundled()
		writeJSON(w, map[string]any{"ok": true, "text": a.whisper.DiagnosticsText(), "voice": a.whisper.Status()})
	})
	mux.HandleFunc("/api/voice/download", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Model   string `json:"model"`
			Consent bool   `json:"consent"`
		}
		if !decode(w, r, &req) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		if err := a.whisper.StartDownload(req.Model, req.Consent); err != nil {
			st := a.whisper.Status()
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "voice": st, "download": st["download"], "engineReady": st["engineReady"]})
			return
		}
		st := a.whisper.Status()
		// Flattened contract: top-level fields AND nested voice object.
		writeJSON(w, map[string]any{"ok": true, "voice": st, "download": st["download"],
			"engineReady": st["engineReady"], "selected": st["selected"], "models": st["models"]})
	})
	mux.HandleFunc("/api/voice/download/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.whisper.CancelDownload()
		writeJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/voice/repair", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		// One-tap repair: verify engine+model hash, re-download whatever
		// is missing/corrupt, smoke-test. Progress via /api/voice/status.
		if err := a.whisper.StartRepair(); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "voice": a.whisper.Status()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "voice": a.whisper.Status()})
	})
	mux.HandleFunc("/api/voice/transcribe", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			AudioBase64 string `json:"audioBase64"`
			Lang        string `json:"lang"`
			Partial     bool   `json:"partial"` // live interim chunk
		}
		if !decode(w, r, &req) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		if req.Lang == "" {
			req.Lang = a.store.Get().VoiceLang
		}
		wav, err := base64.StdEncoding.DecodeString(req.AudioBase64)
		if err != nil || len(wav) > 1_100_000 {
			writeJSON(w, map[string]any{"ok": false, "error": "invalid or too-large audio"})
			return
		}
		if req.Partial {
			text, err := a.whisper.TranscribePartial(wav, req.Lang)
			if err == whisper.ErrTranscribeBusy {
				writeJSON(w, map[string]any{"ok": true, "partial": true, "skipped": true, "text": ""})
				return
			}
			if err != nil {
				code, bn, en := whisper.ClassifyError(err)
				writeJSON(w, map[string]any{"ok": false, "partial": true, "error": en, "code": code, "message": bn})
				return
			}
			writeJSON(w, map[string]any{"ok": true, "partial": true, "text": text})
			return
		}
		text, err := a.whisper.Transcribe(wav, req.Lang)
		if err != nil {
			code, bn, en := whisper.ClassifyError(err)
			writeJSON(w, map[string]any{"ok": false, "error": en, "code": code, "message": bn,
				"voice": a.whisper.Status()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "text": text, "diag": a.whisper.LastDiag()})
	})
	mux.HandleFunc("/api/voice/speak", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Text string `json:"text"`
			Lang string `json:"lang"`
		}
		if !decode(w, r, &req) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		// Synchronous on purpose: the reply only returns after speech ends,
		// so the web UI cannot re-open the mic while Orbital is still
		// talking and hear itself.
		if err := voice.Speak(req.Text, brain.DetectLanguage(req.Text, req.Lang)); err != nil {
			if err == voice.ErrNoBanglaVoice {
				writeJSON(w, map[string]any{"ok": false, "spoken": false, "error": "no_bangla_voice",
					"message":   "No Bangla voice is installed in Windows. Add one in Settings, Time and language, Speech.",
					"messageBn": "উইন্ডোজে বাংলা কণ্ঠ নেই। সেটিংসে সময় ও ভাষা অংশের বক্তৃতা থেকে বাংলা কণ্ঠ যোগ করুন।"})
				return
			}
			writeJSON(w, map[string]any{"ok": false, "spoken": false, "error": "tts_failed",
				"message":   "Could not speak. Please check the Windows voice settings.",
				"messageBn": "কণ্ঠে বলতে পারিনি। উইন্ডোজের কণ্ঠ সেটিংস দেখুন।"})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "spoken": true})
	})
	mux.HandleFunc("/api/voice/stop", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		voice.Stop()
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/learning", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "enabled": a.store.Get().LearningEnabled,
			"entries": a.learnStore().List()})
	})
	mux.HandleFunc("/api/learning/clear", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.learnStore().Clear()
		writeJSON(w, map[string]any{"ok": true, "entries": []any{}})
	})
	mux.HandleFunc("/api/learning/delete", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, map[string]any{"ok": a.learnStore().Delete(req.ID),
			"entries": a.learnStore().List()})
	})
	a.registerLearningShareRoutes(mux)
	// Relay URL setup: stable WSS relay, one-time.
	mux.HandleFunc("/api/connect/relay", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, map[string]any{"ok": true, "relayUrl": a.relayURL(), "relay": a.relayClient().Status(true)})
			return
		}
		if !postOnly(w, r) {
			return
		}
		var req struct {
			RelayURL string `json:"relayUrl"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		u := strings.TrimSpace(req.RelayURL)
		if u != "" && !validRelayURL(u) {
			writeJSON(w, map[string]any{"ok": false, "error": "Relay URL must start with https://"})
			return
		}
		_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = u })
		writeJSON(w, map[string]any{"ok": true, "relayUrl": u, "message": "Relay saved. Press Connect Muse."})
	})
	// One-click Connect Muse: relay first with tunnel fallback.
	mux.HandleFunc("/api/connect/start", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			ConsentDownload bool `json:"consentDownload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if a.stoppedReply(w) {
			return
		}
		a.connectMu.Lock()
		defer a.connectMu.Unlock()
		ts, rs := a.bridgeStates()
		if ts == "connecting" || ts == "ready" || rs == "connecting" || rs == "ready" {
			// Retry after a verification failure is a fresh ladder
			// (relay first again, tunnel fallback same attempt),
			// never a dead button returning the same failed state.
			endpoint, provider, ready := a.currentBridgeEndpoint()
			if ready && a.ensureVerification(endpoint, provider) == "failed" {
				if a.tunnel != nil {
					a.tunnel.Stop()
				}
				a.relayClient().Stop()
				a.clearVerification()
				a.relaySkip.Store(false)
				a.relayVerifySkip.Store(false)
				ts, rs = a.bridgeStates()
			} else {
				a.setMusePaired(true) // pressing Connect = pairing intent
				a.refreshMuseEnabled()
				st := a.connectStatus()
				writeJSON(w, map[string]any{"ok": true, "connect": st, "state": st["state"],
					"stateDetail": st["stateDetail"], "sizeMb": st["sizeMb"],
					"message": st["message"], "installed": st["installed"]})
				return
			}
		}
		// Fresh Connect retries the relay first (its URL was kept).
		// needs_download is the consent continuation of THIS
		// attempt's tunnel fallback, so relaySkip survives it.
		if ts != "needs_download" {
			a.relaySkip.Store(false)
			a.relayVerifySkip.Store(false)
		}
		gen := a.connectGen.Add(1)
		a.connectConsent.Store(req.ConsentDownload)
		if a.relayURL() != "" && !a.relaySkip.Load() {
			// permanent pairing: NEVER rotate on Connect —
			// same token/room forever until explicit Disconnect,
			// so Muse never needs new details.
			a.setMusePaired(true)
			a.relayClient().Start(a.relayURL(), a.museToken(), a.mcpHandler())
			a.refreshMuseEnabled()
			go a.relayFallback(req.ConsentDownload, gen, relayFallbackAfter)
			st := a.connectStatus()
			writeJSON(w, map[string]any{"ok": true, "connect": st, "state": st["state"],
				"stateDetail": st["stateDetail"], "message": st["message"],
				"sizeMb": st["sizeMb"], "installed": st["installed"]})
			return
		}
		// needs_download consent gate BEFORE rotating: declining
		// must not kill the previous pairing.
		if !req.ConsentDownload {
			if err := a.tunnel.Start(false); err != nil {
				st := a.connectStatus()
				writeJSON(w, map[string]any{"ok": false, "connect": st, "state": st["state"],
					"stateDetail": st["stateDetail"], "sizeMb": st["sizeMb"],
					"message": st["message"], "installed": st["installed"],
					"error": err.Error(), "needsDownload": st["state"] == "needs_download"})
				return
			}
			// Started without download (helper/ssh present): token
			// was not rotated; pairing stays valid. Tunnel-only
			// Connect must also persist pairing intent, or restart
			// never auto-reconnects (relay branch already did).
			a.setMusePaired(true)
			a.refreshMuseEnabled()
			st := a.connectStatus()
			writeJSON(w, map[string]any{"ok": true, "connect": st, "state": st["state"],
				"stateDetail": st["stateDetail"], "sizeMb": st["sizeMb"],
				"message": st["message"], "installed": st["installed"]})
			return
		}
		a.setMusePaired(true) // pairing intent persists; token stable
		err := a.tunnel.Start(true)
		a.refreshMuseEnabled()
		st := a.connectStatus()
		out := map[string]any{"ok": err == nil, "connect": st,
			"state": st["state"], "stateDetail": st["stateDetail"],
			"sizeMb": st["sizeMb"], "message": st["message"], "installed": st["installed"]}
		if err != nil {
			out["error"] = err.Error()
			out["needsDownload"] = st["state"] == "needs_download"
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("/api/connect/status", func(w http.ResponseWriter, r *http.Request) {
		st := a.connectStatus()
		st["ok"] = true
		st["connect"] = a.connectStatus()
		writeJSON(w, st)
	})
	mux.HandleFunc("/api/connect/copy", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		// hold connectMu across the whole check+issue so a
		// concurrent disconnect/rotate cannot slip a stale pairing
		// out; generation is rechecked right before issuing.
		a.connectMu.Lock()
		defer a.connectMu.Unlock()
		gen := a.tokenGen.Load()
		if system.IsStopped() || !a.store.Get().MuseEnabled {
			writeJSON(w, map[string]any{"ok": false,
				"error":   "Not ready yet. Press Connect Muse, wait for Ready, then copy.",
				"message": "Not ready yet. Press Connect Muse, wait for Ready, then copy.", "messageBn": "এখনো প্রস্তুত নয়। Connect Muse চেপে Ready হওয়া পর্যন্ত অপেক্ষা করুন, তারপর কপি করুন।"})
			return
		}
		// Copy only the exact endpoint that passed ping+observe
		// verification; transport-ready alone refuses.
		endpoint, provider, ready := a.currentBridgeEndpoint()
		if vs := a.ensureVerification(endpoint, provider); !ready || vs != "verified" {
			writeJSON(w, map[string]any{"ok": false, "error": "Not ready yet. Wait for Ready, then copy.",
				"message": "Not ready yet. Wait for Ready, then copy.", "messageBn": "এখনো প্রস্তুত নয়। Ready হলে কপি করুন।"})
			return
		}
		tok := a.museToken()
		// Recheck: same generation, same endpoint, still enabled.
		ep2, _, ready2 := a.currentBridgeEndpoint()
		if a.tokenGen.Load() != gen || !ready2 || ep2 != endpoint ||
			system.IsStopped() || !a.store.Get().MuseEnabled {
			writeJSON(w, map[string]any{"ok": false, "error": "Not ready yet. Wait for Ready, then copy.",
				"message": "Not ready yet. Wait for Ready, then copy.", "messageBn": "এখনো প্রস্তুত নয়। Ready হলে কপি করুন।"})
			return
		}
		copyText := muse.SetupPrompt(endpoint, tok)
		if link := muse.ShortLink(endpoint, tok); provider == "relay" && link != "" {
			// Probe the exact short link (no Authorization: token is
			// in the link); any failure falls back to the old paste
			// instead of handing out a link that 401s.
			if ping, err := postVerifyToolTimeout(link, "", "desktop_ping", map[string]any{"orbital_verify": true}, 15*time.Second); err == nil && strings.Contains(verifyContentText(ping), "orbital-ok") {
				copyText = "Orbital bridge: " + link
			}
		}
		writeJSON(w, map[string]any{"ok": true, "copyText": copyText})
	})
	mux.HandleFunc("/api/connect/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.connectMu.Lock()
		defer a.connectMu.Unlock()
		a.connectGen.Add(1) // pending relay-fallback timers are stale now
		a.relaySkip.Store(false)
		a.relayVerifySkip.Store(false)
		a.clearMuseConnected()
		a.clearMuseQueue()
		a.clearVerification()
		if a.tunnel != nil {
			a.tunnel.Stop()
		}
		a.relayClient().Stop()
		a.setMusePaired(false) // explicit Disconnect ends permanent pairing
		// Unconditional rotate: pairing details copied earlier must be
		// revoked even if the bridge happened to be inactive right now.
		a.rotateMuseToken()
		_, _ = a.store.Update(func(c *config.Config) { c.MuseEnabled = false })
		st := a.connectStatus()
		writeJSON(w, map[string]any{"ok": true, "connect": st, "state": st["state"], "sizeMb": st["sizeMb"]})
	})

	// Floating pill window control (Skydive pattern).
	mux.HandleFunc("/api/ui/hide", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		if runtime.GOOS == "darwin" {
			// Mac X/cross = full close: shell+backend+tunnel+sidecar
			// all exit, nothing runs in background (user rule).
			// Hide remains available separately in the menu bar.
			writeJSON(w, map[string]any{"ok": true, "quitting": true})
			go func() { time.Sleep(150 * time.Millisecond); a.quitApp() }()
			return
		}
		_ = a.uiMgr.ClearOverlay()
		err := a.uiMgr.HidePill() // X: fully hide window+orb+overlay; tray remains
		writeJSON(w, map[string]any{"ok": err == nil, "hidden": true})
	})
	// big-window titlebar: real minimize (taskbar) and
	// manual work-area maximize toggle. Windows normal-window
	// behaviour; the stub records state off Windows (Mac untouched:
	// JS only calls these on Windows big).
	mux.HandleFunc("/api/ui/minimize", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		err := a.uiMgr.MinimizeWindow()
		writeJSON(w, map[string]any{"ok": err == nil, "minimized": err == nil})
	})
	mux.HandleFunc("/api/ui/maximize", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		maximized, err := a.uiMgr.ToggleMaximize()
		writeJSON(w, map[string]any{"ok": err == nil, "maximized": maximized})
	})
	mux.HandleFunc("/api/ui/state", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			// Single source of truth for pill shape + stop sequence; the
			// web UI polls this so Ctrl+Shift+Space/tray/Esc-Esc (native)
			// and the inner UI can never disagree.
			pillAff, overlayAff := a.uiMgr.AffinityOK()
			cfg := a.store.Get()
			writeJSON(w, map[string]any{
				"mode": string(a.uiMgr.PillState()), "stopSeq": a.stopSeq.Load(), "settingsSeq": a.settingsSeq.Load(),
				"stopped": system.IsStopped(), "guideMode": cfg.GuideMode,
				"safeMode": cfg.SafeMode, "approvals": a.approvals.Pending(),
				"connect": a.connectStatus(), "museReplies": a.drainMuseReplies(), "musePending": a.musePendingInfo(), "liveVoice": a.liveVoiceOn.Load(),
				"pillAffinity": pillAff, "overlayAffinity": overlayAff,
				"maximized":       a.uiMgr.Maximized(),
				"closeRequestSeq": a.uiMgr.CloseRequestSeq(),
			})
			return
		}
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Mode string `json:"mode"`
		}
		if !decode(w, r, &req) {
			return
		}
		state := ui.PillState(req.Mode)
		if err := a.uiMgr.ResizePill(state); err != nil {
			// Listening/working keep pill size; invalid modes are ignored softly.
			writeJSON(w, map[string]any{"ok": false, "error": "invalid mode"})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "mode": req.Mode})
	})
	mux.HandleFunc("/api/ui/move", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			DX  int  `json:"dx"`
			DY  int  `json:"dy"`
			End bool `json:"end"`
		}
		if !decode(w, r, &req) {
			return
		}
		x, y, zone, err := a.uiMgr.MovePill(req.DX, req.DY, req.End)
		writeJSON(w, map[string]any{"ok": err == nil, "x": x, "y": y, "zone": string(zone)})
	})
	mux.HandleFunc("/api/ui/overlay", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Kind string  `json:"kind"`
			X    float64 `json:"x"`
			Y    float64 `json:"y"`
			W    float64 `json:"w"`
			H    float64 `json:"h"`
			Text string  `json:"text"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Kind == "clear" {
			_ = a.uiMgr.ClearOverlay()
			writeJSON(w, map[string]any{"ok": true})
			return
		}
		st := system.SafeStats()
		px, py := int(req.X), int(req.Y)
		if req.X > 0 && req.X <= 1 && req.Y > 0 && req.Y <= 1 { // normalized coords
			px, py = int(req.X*float64(st.ScreenWidth)), int(req.Y*float64(st.ScreenHeight))
		}
		radius := 36
		if req.W > 1 {
			radius = int(req.W / 2)
		}
		err := a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayKind(req.Kind), X: px, Y: py, Radius: radius, Text: req.Text, DurationMS: 6000})
		writeJSON(w, map[string]any{"ok": err == nil})
	})
	mux.HandleFunc("/api/ui/typing", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Typing bool `json:"typing"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.uiMgr.SetTyping(req.Typing)
		writeJSON(w, map[string]any{"ok": true})
	})
	// Outside-click collapse guards from JS (recording/working/approval/typing).
	mux.HandleFunc("/api/ui/guard", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Recording bool `json:"recording"`
			Working   bool `json:"working"`
			Approval  bool `json:"approval"`
			Typing    bool `json:"typing"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.uiMgr.SetCollapseGuards(ui.CollapseGuards{
			Recording: req.Recording, Working: req.Working,
			Approval: req.Approval || len(a.approvals.Pending()) > 0,
			Typing:   req.Typing,
		})
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/update/check", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		// No stoppedReply: update is the recovery path; a stopped latch
		// must not masquerade as "already newest" (v4.1 bug).
		st := updater.Check()
		writeJSON(w, map[string]any{
			"ok": true, "available": st.Available, "version": st.LatestVersion,
			"latestVersion": st.LatestVersion, "currentVersion": st.CurrentVersion,
			"notes": st.ReleaseNotes, "releaseNotes": st.ReleaseNotes,
			"assetSize": st.AssetSize,
			"message":   st.Message, "messageBn": st.MessageBN, "configured": st.Configured,
			"state": st.State, "error": st.Error,
		})
	})
	mux.HandleFunc("/api/update/status", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		p := updater.Progress()
		writeJSON(w, map[string]any{"ok": true, "phase": p.Phase, "percent": p.Percent,
			"downloadPercent": p.DownloadPercent, "installPercent": p.InstallPercent,
			"downloadedBytes": p.DownloadedBytes, "totalBytes": p.TotalBytes,
			"message": p.Message, "messageBn": p.MessageBN, "version": p.Version,
			"errorId": p.ErrorID, "stage": p.Stage})
	})
	mux.HandleFunc("/api/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		st := updater.Check()
		if !st.Available {
			writeJSON(w, map[string]any{"ok": false, "available": false, "state": st.State,
				"message": st.Message, "messageBn": st.MessageBN,
				"latestVersion": st.LatestVersion, "currentVersion": st.CurrentVersion})
			return
		}
		// Permission exactly once, at the install moment, with the
		// close/restart told plainly. Cancel = defer to later.
		for _, pend := range a.approvals.Pending() {
			if d, _ := pend["description"].(string); strings.HasPrefix(d, "Install Orbital") {
				writeJSON(w, map[string]any{"ok": false, "needsApproval": true,
					"approvalId": pend["approvalId"], "description": d,
					"descriptionBn": pend["descriptionBn"], "tier": 3,
					"consequence": pend["consequence"], "reversible": pend["reversible"]})
				return
			}
		}
		desc := "Install Orbital update now? Orbital will close and reopen itself."
		if st.LatestVersion != "" {
			desc = "Install Orbital v" + st.LatestVersion + " now? Orbital will close and reopen itself."
		}
		id := a.approvals.Create(desc, 3, func() (string, error) {
			// root fix: explicit Allow-once for the update IS the
			// consent; the Stop latch must not refuse it ("Stopped:
			// update not installed" bug). Update is the recovery path.
			wasStopped := system.IsStopped()
			system.SetStopped(false)
			msg, err := updater.Apply()
			if err != nil && wasStopped {
				system.SetStopped(true) // failed update must not silently resume
			}
			return msg, err
		})
		consequence, reversible, _ := a.approvals.Lookup(id)
		resp := map[string]any{"ok": false, "needsApproval": id != "", "approvalId": id, "description": desc, "descriptionBn": security.DescriptionBN(desc), "tier": 3, "consequence": consequence, "reversible": reversible}
		if id == "" {
			resp["message"] = "Too many approvals waiting. Decide one first, then try again."
			resp["messageBn"] = "অনেক অনুমতি অপেক্ষা করছে। আগে একটা ঠিক করুন, তারপর আবার চেষ্টা করুন।"
		}
		writeJSON(w, resp)
	})

	mux.HandleFunc("/api/mac/permissions", func(w http.ResponseWriter, r *http.Request) {
		perm := system.CheckPermissions()
		if r.URL.Query().Get("force") == "1" {
			perm = system.CheckPermissionsForce()
		}
		writeJSON(w, map[string]any{"ok": true, "permissions": perm})
	})
	mux.HandleFunc("/api/mac/permissions/open", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Which string `json:"which"`
		}
		_ = decode(w, r, &req)
		res := system.OpenPermissionSettings(req.Which)
		writeJSON(w, map[string]any{"ok": res.OK, "message": res.Message})
	})
	mux.HandleFunc("/api/update/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		writeJSON(w, map[string]any{"ok": updater.CancelApply(),
			"message":   "Update cancelled. Previous version keeps running.",
			"messageBn": "আপডেট বাতিল হয়েছে। আগের সংস্করণই চলছে।"})
	})

	a.aiRoutes(mux)
	a.brainRoutes(mux)
	a.llmRoutes(mux)
	a.chatStreamRoute(mux)
	a.liveVoiceRoutes(mux)
}

func writeJSON(w http.ResponseWriter, v any) {
	// Marshal first + Content-Length: chunked responses
	// through tunnels can arrive truncated (IncompleteRead).
	data, err := json.Marshal(v)
	if err != nil {
		data = []byte(`{"ok":false,"error":"encode failed"}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	_, _ = w.Write(data)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
