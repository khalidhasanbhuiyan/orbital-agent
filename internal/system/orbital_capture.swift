// OrbitalCapture: the ONE macOS process that touches Screen
// Recording / Accessibility / Microphone TCC. It lives inside
// Orbital.app/Contents/Helpers and is ad-hoc signed with the
// bundle identifier + identifier-only designated requirement, so
// its TCC identity is stable across updates/recompiles (a loose
// binary's cdhash changes every build and macOS asks again).
//
// v7.21.6: CGDisplayCreateImage is unavailable in the macOS 26
// SDK, so the old helper failed to compile (swiftc exit 1) and
// every permission read false. Capture now uses ScreenCaptureKit
// (SCScreenshotManager, macOS 14+). Preflight is CGPreflight first
// (never prompts); only when that says granted do we verify with
// SCShareableContent, so a missing grant never triggers a prompt
// from preflight/capture. Requesting happens only in the explicit
// request-screen mode (user click).
//
// Modes: version | preflight | request-screen | capture <png-path>
// Exit codes: 2 usage, 3 screen-permission-missing,
// 4 capture-failed, 5 encode-failed, 6 preflight-failed,
// 7 capture-unsupported (macOS < 14).
import Foundation
import CoreGraphics
import ApplicationServices
import AVFoundation
import ImageIO
import UniformTypeIdentifiers
import ScreenCaptureKit

let helperVersion = "orbital-capture-3"

func emitJSON(_ obj: [String: Any]) {
    if let data = try? JSONSerialization.data(withJSONObject: obj),
       let s = String(data: data, encoding: .utf8) {
        print(s)
    }
}

func fail(_ code: Int32, _ token: String, _ detail: String = "") -> Never {
    fputs(detail.isEmpty ? "\(token)\n" : "\(token): \(detail)\n", stderr)
    exit(code)
}

// Run an async block to completion from top-level code with a
// hard timeout so the helper can never hang the backend.
func runAsync<T>(_ timeout: TimeInterval, _ body: @escaping () async throws -> T) -> Result<T, Error> {
    let sem = DispatchSemaphore(value: 0)
    var result: Result<T, Error>!
    Task {
        do { result = .success(try await body()) }
        catch { result = .failure(error) }
        sem.signal()
    }
    if sem.wait(timeout: .now() + timeout) == .timedOut {
        return .failure(NSError(domain: "OrbitalCapture", code: -1,
                                userInfo: [NSLocalizedDescriptionKey: "timed out"]))
    }
    return result
}

let args = CommandLine.arguments
let mode = args.count > 1 ? args[1] : "preflight"

switch mode {
case "version":
    print(helperVersion)

case "preflight":
    let ax = AXIsProcessTrusted()
    let mic = AVCaptureDevice.authorizationStatus(for: .audio) == .authorized
    var screen = false
    var preflightError = ""
    if CGPreflightScreenCaptureAccess() {
        // Granted per TCC: verify ScreenCaptureKit can actually
        // enumerate displays for this identity. No prompt expected
        // after a grant; a throw here is a preflight failure,
        // reported distinctly, not silently "permission missing".
        switch runAsync(6, { try await SCShareableContent.current }) {
        case .success(let content):
            screen = !content.displays.isEmpty
            if !screen { preflightError = "no displays in shareable content" }
        case .failure(let err):
            preflightError = err.localizedDescription
        }
    }
    emitJSON(["screen": screen, "accessibility": ax, "microphone": mic,
              "preflightError": preflightError, "helperVersion": helperVersion])

case "request-screen":
    // Only ever called from an explicit user click in Orbital.
    let ok = CGRequestScreenCaptureAccess()
    emitJSON(["screen": ok])

case "capture":
    guard args.count > 2 else { fail(2, "usage", "capture <path>") }
    // No prompt loop and no capture without permission: fail fast
    // with the distinct permission code; backend reports it.
    guard CGPreflightScreenCaptureAccess() else {
        fail(3, "screen-permission-missing")
    }
    guard #available(macOS 14.0, *) else {
        fail(7, "capture-unsupported", "ScreenCaptureKit screenshot needs macOS 14+")
    }
    let path = args[2]
    let shot = runAsync(15) { () async throws -> CGImage in
        guard #available(macOS 14.0, *) else {
            throw NSError(domain: "OrbitalCapture", code: -3,
                          userInfo: [NSLocalizedDescriptionKey: "capture-unsupported"])
        }
        let content = try await SCShareableContent.current
        let mainID = CGMainDisplayID()
        guard let display = content.displays.first(where: { $0.displayID == mainID })
                ?? content.displays.first else {
            throw NSError(domain: "OrbitalCapture", code: -2,
                          userInfo: [NSLocalizedDescriptionKey: "no display available"])
        }
        let filter = SCContentFilter(display: display, excludingWindows: [])
        let config = SCStreamConfiguration()
        // pointPixelScale is Float, contentRect is CGFloat:
        // convert before multiplying (Swift 6.3 typecheck).
        let scale = CGFloat(max(filter.pointPixelScale, 1))
        config.width = Int(filter.contentRect.width * scale)
        config.height = Int(filter.contentRect.height * scale)
        config.showsCursor = true
        config.captureResolution = .best
        config.pixelFormat = kCVPixelFormatType_32BGRA
        return try await SCScreenshotManager.captureImage(
            contentFilter: filter, configuration: config)
    }
    let img: CGImage
    switch shot {
    case .success(let image):
        img = image
    case .failure(let err):
        // SCStreamError userDeclined (-3801) means TCC said no
        // despite preflight: that is permission, not capture.
        let ns = err as NSError
        if ns.domain == "com.apple.ScreenCaptureKit.SCStreamErrorDomain" && ns.code == -3801 {
            fail(3, "screen-permission-missing", err.localizedDescription)
        }
        fail(4, "capture-failed", err.localizedDescription)
    }
    let url = URL(fileURLWithPath: path) as CFURL
    guard let dest = CGImageDestinationCreateWithURL(
            url, UTType.png.identifier as CFString, 1, nil) else {
        fail(5, "encode-failed", "cannot create PNG destination")
    }
    CGImageDestinationAddImage(dest, img, nil)
    guard CGImageDestinationFinalize(dest) else {
        fail(5, "encode-failed", "PNG finalize failed")
    }
    print("ok \(img.width)x\(img.height)")

default:
    fail(2, "unknown-mode", mode)
}
