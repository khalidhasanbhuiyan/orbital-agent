// Orbital for MacBook — native floating pill shell.
// Borderless non-activating NSPanel (always on top, all Spaces, always
// visible in screenshots/screen share via sharingType=.readWrite) hosting WKWebView with the
// exact same Orbital UI/brain backend as Windows. Resizes with the UI
// mode (orb/pill/ask/expanded), menu-bar icon, mic permission for voice.
// Built on macOS (swiftc / GitHub Actions macos runner); the Go backend
// is the universal binary next to it in Orbital.app/Contents/MacOS.
import AppKit
import WebKit
import AVFoundation

final class PillPanel: NSPanel {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
}

final class AppDelegate: NSObject, NSApplicationDelegate, WKScriptMessageHandler, WKUIDelegate, WKNavigationDelegate, NSWindowDelegate {
    var panel: PillPanel!
    var web: WKWebView!
    var statusItem: NSStatusItem!
    // Launch URL is loopback ONLY: a non-loopback argv URL (or one
    // with credentials) is refused outright (about:blank, nothing
    // trusted) so the shell can never be pointed at a remote origin
    // that would inherit bridge/mic trust.
    static func validatedLoopbackURLString(_ raw: String?) -> String {
        guard let raw = raw, let u = URL(string: raw),
              (u.scheme == "http" || u.scheme == "https"),
              u.user == nil, u.password == nil,
              let host = u.host?.lowercased() else { return "about:blank" }
        let loopback = host == "localhost" || host == "::1" ||
            host.hasPrefix("127.")
        // 127. prefix alone is not enough: remaining octets numeric.
        if host.hasPrefix("127.") {
            let parts = host.split(separator: ".")
            guard parts.count == 4,
                  parts.allSatisfy({ !$0.isEmpty && $0.allSatisfy({ $0.isNumber }) &&
                      (Int($0) ?? 256) <= 255 }) else { return "about:blank" }
        }
        return loopback ? raw : "about:blank"
    }
    let urlString = AppDelegate.validatedLoopbackURLString(
        CommandLine.arguments.count > 1 ? CommandLine.arguments[1]
                                        : "http://127.0.0.1:8765/")
    let sizes: [String: NSSize] = [
        "orb": NSSize(width: 56, height: 56),
        "pill": NSSize(width: 288, height: 52),
        "listening": NSSize(width: 288, height: 52),
        "working": NSSize(width: 288, height: 52),
        "ask": NSSize(width: 320, height: 192),
        "expanded": NSSize(width: 340, height: 440),
    ]

    // Verified local UI origin: exact scheme/host/port from the
    // launch URL (backend passes http://127.0.0.1:<port>/).
    var trustedURL: URL? { URL(string: urlString) }
    func isTrusted(_ url: URL?) -> Bool {
        guard let t = trustedURL, let u = url else { return false }
        return u.scheme == t.scheme && u.host == t.host &&
            (u.port ?? (u.scheme == "https" ? 443 : 80)) ==
            (t.port ?? (t.scheme == "https" ? 443 : 80))
    }
    // Explicit voice session: local UI arms this via bridge right
    // before getUserMedia; mic grant only inside the window.
    var voiceSessionArmedUntil: Date = .distantPast
    // Absolute cap for one authenticated voice session: re-arming
    // (live-voice reopen, wake loop) may extend the 60s window only
    // up to this cap, never beyond it without a fresh native action.
    var voiceSessionCapUntil: Date = .distantPast
    // Last REAL native user action (mouse/key in the pill panel),
    // seen by an NSEvent local monitor. Page script cannot forge
    // this: JS clicks/messages produce no NSEvent in the panel.
    var lastNativeUserActionAt: Date = .distantPast
    var userActionMonitor: Any? = nil
    func hasRecentNativeUserAction(within seconds: TimeInterval) -> Bool {
        let age = Date().timeIntervalSince(lastNativeUserActionAt)
        return age >= 0 && age <= seconds
    }

    func applicationDidFinishLaunching(_ n: Notification) {
        // Regular app: Dock icon + Force Quit Applications entry must
        // show Orbital (accessory/LSUIElement hid it while orb stayed).
        // Menu-bar icon + floating pill remain as before.
        ProcessInfo.processInfo.processName = "Orbital"
        NSApp.setActivationPolicy(.regular)
        let cfg = WKWebViewConfiguration()
        cfg.mediaTypesRequiringUserActionForPlayback = []
        let bridge = """
        (function(){var last='';function send(){var m=document.body.getAttribute('data-mode')||'pill';
        if(m!==last){last=m;window.webkit.messageHandlers.orbital.postMessage(m);}}
        new MutationObserver(send).observe(document.body,{attributes:true,attributeFilter:['data-mode']});
        setInterval(send,400);send();})();
        """
        cfg.userContentController.addUserScript(
            WKUserScript(source: bridge, injectionTime: .atDocumentEnd, forMainFrameOnly: true))
        cfg.userContentController.add(self, name: "orbital")

        let size = sizes["pill"]!
        panel = PillPanel(contentRect: NSRect(origin: .zero, size: size),
                          styleMask: [.borderless, .nonactivatingPanel],
                          backing: .buffered, defer: false)
        panel.level = .floating
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary]
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.isMovableByWindowBackground = true
        panel.sharingType = .readWrite // always show in screenshot/screen share (user choice)
        panel.hidesOnDeactivate = false

        web = WKWebView(frame: NSRect(origin: .zero, size: size), configuration: cfg)
        web.uiDelegate = self
        web.navigationDelegate = self
        web.setValue(false, forKey: "drawsBackground")
        web.autoresizingMask = [.width, .height]
        if let url = URL(string: urlString) { web.load(URLRequest(url: url)) }
        panel.contentView = web
        dockTopCenter(size)
        panel.orderFrontRegardless()
        userActionMonitor = NSEvent.addLocalMonitorForEvents(
            matching: [.leftMouseDown, .keyDown]) { [weak self] event in
            if let self = self, event.window === self.panel {
                self.lastNativeUserActionAt = Date()
            }
            return event
        }

        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        statusItem.button?.title = "◉"
        let menu = NSMenu()
        menu.addItem(NSMenuItem(title: "Show Orbital", action: #selector(showPill), keyEquivalent: ""))
        menu.addItem(NSMenuItem(title: "Hide Orbital", action: #selector(hidePill), keyEquivalent: ""))
        menu.addItem(.separator())
        menu.addItem(NSMenuItem(title: "Quit Orbital", action: #selector(quit), keyEquivalent: "q"))
        statusItem.menu = menu

        // Cmd+Q must quit the WHOLE system, not just hide the pill.
        let mainMenu = NSMenu()
        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(NSMenuItem(title: "Quit Orbital", action: #selector(quit), keyEquivalent: "q"))
        appItem.submenu = appMenu
        mainMenu.addItem(appItem)
        NSApp.mainMenu = mainMenu
        panel.delegate = self
        startBackendWatchdog()

        // Sleep/wake recovery: re-show the pill and reload the UI
        // if the backend connection went stale while asleep.
        NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.didWakeNotification, object: nil, queue: .main
        ) { [weak self] _ in
            guard let self = self else { return }
            self.panel.orderFrontRegardless()
            if self.web.url == nil { self.web.reload() }
        }
    }

    func dockTopCenter(_ size: NSSize) {
        guard let screen = NSScreen.main else { return }
        let vf = screen.visibleFrame
        let x = vf.midX - size.width / 2
        let y = vf.maxY - size.height - 8
        panel.setFrame(NSRect(x: x, y: y, width: size.width, height: size.height), display: true, animate: true)
    }

    func userContentController(_ c: WKUserContentController, didReceive msg: WKScriptMessage) {
        // Only the verified local UI main frame may drive the shell.
        guard msg.frameInfo.isMainFrame, isTrusted(msg.frameInfo.request.url),
              let mode = msg.body as? String else { return }
        if mode == "voice-session-start" {
            // Page script alone can NEVER arm the mic. Initial arming
            // requires a real native user action in the pill within
            // 15s (mic/live/wake-enable click or key). Continuation
            // re-arms of an already-authenticated session are allowed
            // only while armed and only up to the absolute cap.
            let now = Date()
            if hasRecentNativeUserAction(within: 15) {
                voiceSessionCapUntil = now.addingTimeInterval(1800)
                voiceSessionArmedUntil = now.addingTimeInterval(60)
            } else if now < voiceSessionArmedUntil && now < voiceSessionCapUntil {
                voiceSessionArmedUntil = min(now.addingTimeInterval(60),
                                              voiceSessionCapUntil)
            }
            return
        }
        if mode == "voice-session-end" {
            voiceSessionArmedUntil = .distantPast
            voiceSessionCapUntil = .distantPast
            return
        }
        guard let size = sizes[mode] else { return }
        if panel.frame.size != size { dockTopCenter(size) }
    }

    // Navigation allowlist: only verified local UI loads inside the
    // pill. External http(s) opens in the default browser; every
    // other scheme/navigation is blocked.
    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        let url = navigationAction.request.url
        if isTrusted(url) || url?.absoluteString == "about:blank" {
            decisionHandler(.allow)
            return
        }
        // External http(s) opens in the default browser ONLY on a
        // real user gesture: link-activated navigation AND a native
        // mouse/key action in the pill within 5s. Script-driven
        // navigation (window.open, location=, synthetic click) is
        // blocked. The gesture is consumed so one click cannot be
        // replayed to open more URLs.
        if let url = url, url.scheme == "http" || url.scheme == "https",
           navigationAction.navigationType == .linkActivated,
           hasRecentNativeUserAction(within: 5) {
            lastNativeUserActionAt = .distantPast
            NSWorkspace.shared.open(url)
        }
        decisionHandler(.cancel)
    }

    // Microphone ONLY, and only for the verified local UI main
    // frame during an explicit voice session. Camera, subframes
    // and external origins are always denied.
    func webView(_ webView: WKWebView,
                 requestMediaCapturePermissionFor origin: WKSecurityOrigin,
                 initiatedByFrame frame: WKFrameInfo,
                 type: WKMediaCaptureType,
                 decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        guard type == .microphone, frame.isMainFrame,
              webView === web, isTrusted(frame.request.url),
              let t = trustedURL,
              origin.protocol == t.scheme, origin.host == t.host,
              origin.port == (t.port ?? (t.scheme == "https" ? 443 : 80)),
              Date() < voiceSessionArmedUntil else {
            decisionHandler(.deny)
            return
        }
        // Check before request: granted -> grant silently (never re-ask);
        // denied/restricted -> deny without prompting; only
        // notDetermined triggers the one system prompt.
        switch AVCaptureDevice.authorizationStatus(for: .audio) {
        case .authorized:
            decisionHandler(.grant)
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .audio) { granted in
                DispatchQueue.main.async { decisionHandler(granted ? .grant : .deny) }
            }
        default:
            decisionHandler(.deny)
        }
    }

    @objc func showPill() { panel.orderFrontRegardless() }
    // Dock icon click re-shows the pill.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        panel.orderFrontRegardless()
        return true
    }
    // Hide is only hide (Orbital keeps running, menu-bar icon stays).
    // Close/Quit below exits everything: shell + backend + tunnel.
    @objc func hidePill() { panel.orderOut(nil) }
    @objc func quit() { NSApp.terminate(nil) }

    // Closing the panel = quit whole system, never background-run.
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        quit()
        return false
    }

    // Every terminate path (menu Quit, Cmd+Q, panel close) tells the
    // backend to quit too, so no Go/tunnel/relay process is left.
    func applicationWillTerminate(_ n: Notification) {
        guard let base = URL(string: urlString),
              var comps = URLComponents(url: base, resolvingAgainstBaseURL: false) else { return }
        comps.path = "/internal/quit"
        comps.query = nil
        guard let url = comps.url else { return }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        if let tok = ProcessInfo.processInfo.environment["ORBITAL_INSTANCE_TOKEN"] {
            req.setValue(tok, forHTTPHeaderField: "X-Orbital-Instance")
        }
        req.timeoutInterval = 2
        let sem = DispatchSemaphore(value: 0)
        URLSession.shared.dataTask(with: req) { _, _, _ in sem.signal() }.resume()
        _ = sem.wait(timeout: .now() + 2)
    }

    // Backend-child cleanup safety (stale PGID fix):
    // - A health-check timeout is NOT death. On health failure we
    //   NEVER signal any process group; the shell just keeps
    //   waiting. (Old code killed snapshot PGIDs after 3 health
    //   fails: a busy backend + reused PGID could kill strangers.)
    // - Cleanup runs ONLY after the exact backend PID is confirmed
    //   dead: kill(pid,0)==ESRCH, or the PID now belongs to a
    //   process with a different start time (PID reuse).
    // - Owned children are recorded as (pid, startTime, pgid) and
    //   rechecked at cleanup: a group is signalled only if an owned
    //   child with identical pid+start still sits in that pgid.
    // - Every snapshot REPLACES the previous one (stale entries are
    //   invalidated, never kept when children disappear).
    struct OwnedChild { let pid: Int32; let start: String; let pgid: Int32 }
    var backendChildren: [OwnedChild] = []
    var backendStart: String? = nil
    var backendDeathHandled = false

    func psRows() -> [Int32: (ppid: Int32, pgid: Int32, start: String)] {
        let ps = Process()
        ps.executableURL = URL(fileURLWithPath: "/bin/ps")
        ps.arguments = ["-axo", "pid=,ppid=,pgid=,lstart="]
        let pipe = Pipe()
        ps.standardOutput = pipe
        guard (try? ps.run()) != nil else { return [:] }
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        ps.waitUntilExit()
        var rows: [Int32: (Int32, Int32, String)] = [:]
        for line in String(decoding: data, as: UTF8.self).split(separator: "\n") {
            let f = line.split(separator: " ", maxSplits: 3)
            if f.count == 4, let pid = Int32(f[0]), let ppid = Int32(f[1]),
               let pgid = Int32(f[2]) {
                rows[pid] = (ppid, pgid, String(f[3]))
            }
        }
        return rows
    }
    var backendPid: Int32? {
        ProcessInfo.processInfo.environment["ORBITAL_BACKEND_PID"].flatMap { Int32($0) }
    }
    func snapshotBackendChildren() {
        guard let bp = backendPid else { return }
        let rows = psRows()
        if backendStart == nil { backendStart = rows[bp]?.start }
        var children: [Int32: [Int32]] = [:]
        for (pid, r) in rows { children[r.ppid, default: []].append(pid) }
        var owned: [OwnedChild] = []
        var queue: [Int32] = [bp]
        var seen: Set<Int32> = [bp]
        while let cur = queue.popLast() {
            for pid in children[cur] ?? [] where !seen.contains(pid) {
                seen.insert(pid)
                queue.append(pid)
                if pid != ProcessInfo.processInfo.processIdentifier,
                   let r = rows[pid] {
                    owned.append(OwnedChild(pid: pid, start: r.start, pgid: r.pgid))
                }
            }
        }
        backendChildren = owned // replace: stale entries invalidated
    }
    // Exact backend death: ESRCH, or PID reused by a process whose
    // start time differs from the recorded backend start.
    func backendDeathConfirmed() -> Bool {
        guard let bp = backendPid else { return false }
        if kill(bp, 0) != 0 { return errno == ESRCH }
        if let start = backendStart, let now = psRows()[bp]?.start {
            return now != start
        }
        return false
    }
    func cleanupOwnedChildrenAfterBackendDeath() {
        guard backendDeathConfirmed() else { return } // never on health fail
        let owned = backendChildren
        backendChildren = []
        signalOwned(owned, SIGTERM)
        Thread.sleep(forTimeInterval: 0.5)
        signalOwned(owned, SIGKILL)
    }
    // Signal owned children after backend death. A process GROUP
    // is signalled ONLY if the whole current group is owned: every
    // member's pid+start matches a recorded owned child (leader
    // included when present). If any member is foreign/unverified
    // (shared or reused PGID), signal ONLY the individually
    // identity-verified owned PIDs, never the group. Identity is
    // rechecked against a fresh ps snapshot on every call, so the
    // SIGKILL pass re-verifies pid+start+pgid all over again.
    func signalOwned(_ owned: [OwnedChild], _ sig: Int32) {
        let rows = psRows()
        let myPgid = getpgrp()
        let myPid = ProcessInfo.processInfo.processIdentifier
        // Individually verified owned children still alive.
        var verified: [OwnedChild] = []
        for child in owned {
            guard child.pid > 1, child.pid != myPid,
                  let r = rows[child.pid], r.start == child.start,
                  r.pgid == child.pgid else { continue }
            verified.append(child)
        }
        var byGroup: [Int32: [OwnedChild]] = [:]
        for child in verified { byGroup[child.pgid, default: []].append(child) }
        for (pgid, members) in byGroup {
            let currentMembers = rows.filter { $0.value.pgid == pgid }
            let wholeGroupOwned = pgid > 1 && pgid != myPgid &&
                !currentMembers.isEmpty &&
                currentMembers.allSatisfy { (pid, r) in
                    members.contains { $0.pid == pid && $0.start == r.start }
                }
            if wholeGroupOwned {
                kill(-pgid, sig)
            } else {
                for child in members { kill(child.pid, sig) }
            }
        }
    }

    // Watchdog: health failure alone NEVER kills anything and never
    // terminates the shell. Only confirmed exact backend death
    // triggers owned-child cleanup + shell self-terminate.
    func startBackendWatchdog() {
        guard let base = URL(string: urlString),
              var comps = URLComponents(url: base, resolvingAgainstBaseURL: false) else { return }
        comps.path = "/healthz"
        comps.query = nil
        guard let url = comps.url else { return }
        snapshotBackendChildren()
        Timer.scheduledTimer(withTimeInterval: 3, repeats: true) { [weak self] _ in
            guard let self = self, !self.backendDeathHandled else { return }
            if self.backendDeathConfirmed() {
                self.backendDeathHandled = true
                self.cleanupOwnedChildrenAfterBackendDeath()
                NSApp.terminate(nil)
                return
            }
            self.snapshotBackendChildren()
            var req = URLRequest(url: url)
            req.timeoutInterval = 2
            // Health result is advisory only: timeout/failure while
            // the backend PID lives means busy, not dead. No kill,
            // no terminate on health failure.
            URLSession.shared.dataTask(with: req) { _, _, _ in }.resume()
        }
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.run()
