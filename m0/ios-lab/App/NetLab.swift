import UIKit
import Network
import UserNotifications

// T9 diagnostics: why does a POST made from a notification action stall when the phone is locked,
// and does a system-managed *background* URLSession (the design's D11 "retry queue" transport) fix it?

/// Per-task delegate for the in-process POST: logs "waiting for connectivity" and per-phase timings.
final class TaskLog: NSObject, URLSessionTaskDelegate {
    let tag: String
    init(tag: String) { self.tag = tag }

    func urlSession(_ s: URLSession, taskIsWaitingForConnectivity t: URLSessionTask) {
        Log.shared.add("[\(tag)] task is WAITING for connectivity")
    }
    func urlSession(_ s: URLSession, task: URLSessionTask, didFinishCollecting m: URLSessionTaskMetrics) {
        NetLab.logMetrics(tag, m)
    }
}

/// Delegate of the background session. Completion may arrive after the app was suspended / relaunched.
final class BGDelegate: NSObject, URLSessionDataDelegate, URLSessionDownloadDelegate {
    static let shared = BGDelegate()

    func urlSession(_ s: URLSession, downloadTask: URLSessionDownloadTask, didFinishDownloadingTo location: URL) {
        Log.shared.add("BG download task \(downloadTask.taskIdentifier) finished (\((try? FileManager.default.attributesOfItem(atPath: location.path)[.size] as? Int) ?? -1) bytes)")
    }

    func urlSession(_ s: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        let parts = (task.taskDescription ?? "?|0").split(separator: "|")
        let tag = String(parts.first ?? "?")
        let t0 = Double(parts.last ?? "0") ?? 0
        let ms = Int((Date().timeIntervalSince1970 - t0) * 1000)
        let status = (task.response as? HTTPURLResponse)?.statusCode ?? -1
        if let error {
            Log.shared.add("BGPOST[\(tag)] failed after \(ms) ms: \(error.localizedDescription)")
        } else {
            Log.shared.add("BGPOST[\(tag)] -> \(status) completed \(ms) ms after the tap (system-managed background session)")
        }
    }
    func urlSession(_ s: URLSession, task: URLSessionTask, didFinishCollecting m: URLSessionTaskMetrics) {
        NetLab.logMetrics("BGPOST[\((task.taskDescription ?? "?").split(separator: "|").first.map(String.init) ?? "?")]", m)
    }
    func urlSession(_ s: URLSession, taskIsWaitingForConnectivity t: URLSessionTask) {
        Log.shared.add("BG task \(t.taskIdentifier) WAITING for connectivity")
    }
    func urlSession(_ s: URLSession, task: URLSessionTask, didSendBodyData n: Int64, totalBytesSent: Int64, totalBytesExpectedToSend: Int64) {
        Log.shared.add("BG task \(task.taskIdentifier) sent \(totalBytesSent)/\(totalBytesExpectedToSend) bytes")
    }
    func urlSession(_ s: URLSession, didBecomeInvalidWithError error: Error?) {
        Log.shared.add("BG session invalidated: \(error?.localizedDescription ?? "-")")
    }
    func urlSessionDidFinishEvents(forBackgroundURLSession session: URLSession) {
        Log.shared.add("BG session: all events delivered (relaunch handler called)")
        DispatchQueue.main.async { NetLab.shared.bgCompletion?(); NetLab.shared.bgCompletion = nil }
    }
}

final class NetLab {
    static let shared = NetLab()
    static let bgID = "lab.approvalhub.m0lab.bg"
    var bgCompletion: (() -> Void)?

    /// Must be created at every launch so a relaunch caused by a finished transfer can reattach to it.
    lazy var bgSession: URLSession = {
        let cfg = URLSessionConfiguration.background(withIdentifier: NetLab.bgID)
        cfg.sessionSendsLaunchEvents = true
        cfg.isDiscretionary = false
        return URLSession(configuration: cfg, delegate: BGDelegate.shared, delegateQueue: nil)
    }()

    static func ms(_ a: Date?, _ b: Date?) -> String {
        guard let a, let b else { return "-" }
        return "\(Int(b.timeIntervalSince(a) * 1000))"
    }
    static func logMetrics(_ tag: String, _ m: URLSessionTaskMetrics) {
        for t in m.transactionMetrics {
            Log.shared.add("[\(tag)] metrics proto=\(t.networkProtocolName ?? "?") reused=\(t.isReusedConnection) cellular=\(t.isCellular) expensive=\(t.isExpensive) dnsMs=\(ms(t.domainLookupStartDate, t.domainLookupEndDate)) connectMs=\(ms(t.connectStartDate, t.connectEndDate)) tlsMs=\(ms(t.secureConnectionStartDate, t.secureConnectionEndDate)) reqToRespMs=\(ms(t.requestStartDate, t.responseStartDate)) fetch=\(t.resourceFetchType.rawValue)")
        }
    }

    /// One-shot snapshot of the network path.
    static func pathSnapshot() async -> String {
        await withCheckedContinuation { (cont: CheckedContinuation<String, Never>) in
            final class Once: @unchecked Sendable { var done = false }
            let once = Once()
            let m = NWPathMonitor()
            m.pathUpdateHandler = { p in
                guard !once.done else { return }
                once.done = true; m.cancel()
                let ifs = p.availableInterfaces.map { "\($0.type)" }.joined(separator: ",")
                cont.resume(returning: "path=\(p.status) ifs=[\(ifs)] expensive=\(p.isExpensive) constrained=\(p.isConstrained) ipv4=\(p.supportsIPv4) ipv6=\(p.supportsIPv6) dns=\(p.supportsDNS)")
            }
            m.start(queue: DispatchQueue(label: "lab.netpath"))
        }
    }

    @MainActor static func envSnapshot() -> String {
        // isProtectedDataAvailable == false  <=>  device is locked (data protection keys evicted).
        "locked=\(!UIApplication.shared.isProtectedDataAvailable) lowPower=\(ProcessInfo.processInfo.isLowPowerModeEnabled)"
    }

    static func logDelivered(_ why: String) {
        UNUserNotificationCenter.current().getDeliveredNotifications { ns in
            let f = DateFormatter(); f.dateFormat = "HH:mm:ss"
            let t = ns.sorted { $0.date < $1.date }.map { "\"\($0.request.content.title)\"@\(f.string(from: $0.date))" }.joined(separator: " | ")
            Log.shared.add("in-NC after \(why): \(t.isEmpty ? "(none)" : t)")
        }
    }

    /// What does the system say about our background tasks right now?
    func dumpTasks(_ why: String) {
        bgSession.getAllTasks { ts in
            if ts.isEmpty { Log.shared.add("BG tasks (\(why)): none outstanding"); return }
            for t in ts {
                Log.shared.add("BG tasks (\(why)): id=\(t.taskIdentifier) desc=\(t.taskDescription ?? "-") state=\(t.state.rawValue) (0=running 1=suspended 2=canceling 3=completed) sent=\(t.countOfBytesSent)/\(t.countOfBytesExpectedToSend) err=\(t.error?.localizedDescription ?? "-")")
            }
        }
    }

    /// Enqueue a background POST without any notification (launch-arg test).
    func selfTest(_ url: String) {
        guard let u = URL(string: url) else { return }
        var req = URLRequest(url: u); req.httpMethod = "POST"; req.timeoutInterval = 10
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let body = (try? JSONSerialization.data(withJSONObject: ["selftest": true, "t_ms": Int(Date().timeIntervalSince1970 * 1000)])) ?? Data()
        backgroundPost(tag: "SELF-caches", req: req, body: body)
        backgroundPost(tag: "SELF-tmp", req: req, body: body, useTmp: true)
        // Same upload to other hosts: is example.com (HTTP/3?) the problem, or all background uploads?
        for (name, host) in [("apple", "https://www.apple.com/"), ("cf", "https://1.1.1.1/")] {
            if let hu = URL(string: host) { var r2 = req; r2.url = hu; backgroundPost(tag: "SELF-up-\(name)", req: r2, body: body) }
        }
        // A plain GET download: does the daemon move ANY bytes for this session?
        if let g = URL(string: "https://www.apple.com/") {
            let t = bgSession.downloadTask(with: g)
            t.taskDescription = "SELF-download|\(Date().timeIntervalSince1970)"
            t.resume()
            Log.shared.add("BGPOST[SELF-download] enqueued (task \(t.taskIdentifier))")
        }
    }

    /// In-process POST (same approach as before) + background-task assertion + waiting/metrics logging.
    func foregroundPost(tag: String, req: URLRequest) async {
        let bgTask = await MainActor.run { UIApplication.shared.beginBackgroundTask(withName: "lab-fg-post") }
        let cfg = URLSessionConfiguration.default
        cfg.waitsForConnectivity = true
        cfg.timeoutIntervalForResource = 25
        let session = URLSession(configuration: cfg)
        let t0 = Date()
        for attempt in 1...2 {
            do {
                let (_, resp) = try await session.data(for: req, delegate: TaskLog(tag: "\(tag) fg#\(attempt)"))
                Log.shared.add("POST[\(tag) fg#\(attempt)] -> \((resp as? HTTPURLResponse)?.statusCode ?? -1) in \(Int(Date().timeIntervalSince(t0) * 1000)) ms")
                break
            } catch {
                Log.shared.add("POST[\(tag) fg#\(attempt)] failed after \(Int(Date().timeIntervalSince(t0) * 1000)) ms: \(error.localizedDescription)")
                try? await Task.sleep(nanoseconds: 1_000_000_000)
            }
        }
        await MainActor.run { UIApplication.shared.endBackgroundTask(bgTask) }
    }

    /// System-managed upload: nsurlsessiond performs it even if this process is suspended or killed.
    func backgroundPost(tag: String, req: URLRequest, body: Data, useTmp: Bool = false) {
        let dir = useTmp ? FileManager.default.temporaryDirectory : FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
        let file = dir.appendingPathComponent("bgpost-\(UUID().uuidString).json")
        do { try body.write(to: file) } catch { Log.shared.add("BGPOST[\(tag)] cannot write body file: \(error)"); return }
        let task = bgSession.uploadTask(with: req, fromFile: file)
        task.taskDescription = "\(tag)|\(Date().timeIntervalSince1970)"
        task.resume()
        Log.shared.add("BGPOST[\(tag)] enqueued (task \(task.taskIdentifier))")
    }
}
