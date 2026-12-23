import SwiftUI
import UserNotifications

// M0 lab app: answers "what can a notification do on iPhone / Apple Watch / AirPods?" with a log you can read.
// Every notification action/response that reaches the app is appended to a persistent log with timestamps
// and the app state at delivery time (active / background / launched-from-killed).

@main
struct LabApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) var delegate
    var body: some Scene { WindowGroup { ContentView() } }
}

final class Log: ObservableObject {
    static let shared = Log()
    @Published var lines: [String] = UserDefaults.standard.stringArray(forKey: "log") ?? []
    func add(_ s: String) {
        let f = DateFormatter(); f.dateFormat = "HH:mm:ss.SSS"
        let line = "\(f.string(from: Date()))  \(s)"
        DispatchQueue.main.async {
            self.lines.append(line)
            UserDefaults.standard.set(self.lines, forKey: "log")
        }
    }
    func clear() { lines = []; UserDefaults.standard.removeObject(forKey: "log") }
}

enum Cat {
    // Identical on iPhone and Watch (Watch mirrors the iPhone's registered categories).
    static let two = "m0.two"          // T1: Approve / Deny
    static let four = "m0.four"        // T2: A / B / C / D  (banner shows 2; long-look shows all?)
    static let text = "m0.text"        // T3: text-input action (Watch: dictation / scribble)
    static let auth = "m0.auth"        // T4: authenticationRequired action
    static let fg = "m0.fg"            // T5: .foreground action (opens the app) vs background
}

final class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    func application(_ application: UIApplication,
                     didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        let c = UNUserNotificationCenter.current()
        c.delegate = self
        // setNotificationCategories REPLACES the app's whole set — including categories the NSE registered for
        // dynamic buttons. Merge instead, and log what was there before (T10: why T8b/T9c "Yes" went nowhere).
        let mine = Self.categories()
        c.getNotificationCategories { existing in
            Log.shared.add("categories BEFORE app set: [\(existing.map { $0.identifier }.sorted().joined(separator: ", "))]")
            let mineIDs = Set(mine.map { $0.identifier })
            let keep = existing.filter { !mineIDs.contains($0.identifier) }
            c.setNotificationCategories(mine.union(keep))
            Log.shared.add("categories AFTER merge: kept \(keep.count) NSE-registered + \(mine.count) static")
        }
        Log.shared.add("launch state=\(Self.state(application)) options=\(launchOptions?.keys.map { $0.rawValue } ?? []) \(NetLab.envSnapshot())")
        _ = NetLab.shared.bgSession          // attach to the background session at every launch
        DispatchQueue.main.asyncAfter(deadline: .now() + 1) { NetLab.shared.dumpTasks("launch") }
        NotificationCenter.default.addObserver(forName: UIApplication.didBecomeActiveNotification, object: nil, queue: .main) { _ in
            NetLab.shared.dumpTasks("didBecomeActive")
        }
        // Harmless without the push entitlement (logs a failure); with it, the device token lands in the log for T8.
        application.registerForRemoteNotifications()
        return true
    }

    /// Public, harmless URL: any HTTP status proves the action could use the network from the background.
    static let defaultEndpoint: String? = "https://example.com/"

    @MainActor static func state(_ app: UIApplication) -> String {
        switch app.applicationState { case .active: "active"; case .inactive: "inactive"; case .background: "background"; @unknown default: "?" }
    }

    static func categories() -> Set<UNNotificationCategory> {
        func a(_ id: String, _ title: String, _ opts: UNNotificationActionOptions = []) -> UNNotificationAction {
            UNNotificationAction(identifier: id, title: title, options: opts)
        }
        let two = UNNotificationCategory(identifier: Cat.two,
            actions: [a("approve", "Approve"), a("deny", "Deny", [.destructive])], intentIdentifiers: [])
        let four = UNNotificationCategory(identifier: Cat.four,
            actions: [a("A", "Option A"), a("B", "Option B"), a("C", "Option C"), a("D", "Option D")], intentIdentifiers: [])
        let text = UNNotificationCategory(identifier: Cat.text,
            actions: [a("ok", "OK"), UNTextInputNotificationAction(identifier: "reply", title: "Reply…", options: [],
                                                                   textInputButtonTitle: "Send", textInputPlaceholder: "Reason")],
            intentIdentifiers: [])
        let auth = UNNotificationCategory(identifier: Cat.auth,
            actions: [a("approve-auth", "Approve (auth)", [.authenticationRequired]), a("deny-noauth", "Deny")], intentIdentifiers: [])
        let fg = UNNotificationCategory(identifier: Cat.fg,
            actions: [a("open", "Open app", [.foreground]), a("bg", "Background")], intentIdentifiers: [])
        return [two, four, text, auth, fg]
    }

    // Foreground presentation: show banner even if the app is open, so tests are visible.
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent n: UNNotification) async -> UNNotificationPresentationOptions {
        Log.shared.add("willPresent id=\(n.request.identifier)")
        return [.banner, .sound, .list]
    }

    // The key hook: fires when an action is tapped on iPhone OR (mirrored) on Apple Watch.
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive r: UNNotificationResponse) async {
        let st = Self.state(UIApplication.shared)
        var line = "RESPONSE action=\(r.actionIdentifier) notif=\(r.notification.request.identifier) cat=\(r.notification.request.content.categoryIdentifier) appState=\(st)"
        if let t = r as? UNTextInputNotificationResponse { line += " text=\"\(t.userText)\"" }
        Log.shared.add(line)

        // T9: prove an action can reach the network from the background (the hub round-trip).
        if let ep = UserDefaults.standard.string(forKey: "endpoint") ?? Self.defaultEndpoint, let url = URL(string: ep), !ep.isEmpty {
            var req = URLRequest(url: url); req.httpMethod = "POST"; req.timeoutInterval = 10
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            var body: [String: Any] = ["action": r.actionIdentifier, "notif": r.notification.request.identifier,
                                       "t_ms": Int(Date().timeIntervalSince1970 * 1000), "appState": st]
            if let t = r as? UNTextInputNotificationResponse { body["text"] = t.userText }
            req.httpBody = try? JSONSerialization.data(withJSONObject: body)
            // T9: two transports side by side, same body — (1) in-process URLSession with waitsForConnectivity and a
            // background-task assertion, (2) system-managed background session (survives suspension).
            // Round 6/T8 showed (1) timing out at 25 s when fired from a locked phone but working when unlocked.
            let tag = String(r.notification.request.identifier.prefix(8))
            let env = await NetLab.envSnapshot()
            Log.shared.add("[\(tag)] env \(env) \(await NetLab.pathSnapshot())")
            NetLab.logDelivered("tap \(r.actionIdentifier)")
            NetLab.shared.dumpTasks("tap")
            NetLab.shared.backgroundPost(tag: tag, req: req, body: req.httpBody ?? Data())
            await NetLab.shared.foregroundPost(tag: tag, req: req)
        }
    }

    func application(_ application: UIApplication, handleEventsForBackgroundURLSession identifier: String,
                     completionHandler: @escaping () -> Void) {
        Log.shared.add("handleEventsForBackgroundURLSession id=\(identifier) (app relaunched for a finished transfer)")
        _ = NetLab.shared.bgSession          // re-attach to the session so delegate callbacks arrive
        NetLab.shared.bgCompletion = completionHandler
    }

    func application(_ app: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) {
        let hex = token.map { String(format: "%02x", $0) }.joined()
        UserDefaults.standard.set(hex, forKey: "apns")
        Log.shared.add("APNs token: \(hex)")
    }
    func application(_ app: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        Log.shared.add("APNs register failed (expected on a free Apple ID): \(error.localizedDescription)")
    }
}

struct ContentView: View {
    @ObservedObject var log = Log.shared
    @State private var endpoint = UserDefaults.standard.string(forKey: "endpoint") ?? ""
    @State private var delay = 10.0
    @State private var authStatus = "?"
    @State private var lastSeq = Date.distantPast

    var body: some View {
        NavigationView {
            List {
                Section("Setup") {
                    Button("1. Request notification permission") { request() }
                    Text("Permission: \(authStatus)").font(.footnote)
                    Button("Register for remote push (paid account only)") { UIApplication.shared.registerForRemoteNotifications() }
                    TextField("Action POST endpoint (e.g. http://192.168.1.5:8099/act)", text: $endpoint)
                        .textInputAutocapitalization(.never).autocorrectionDisabled()
                        .onChange(of: endpoint) { _, new in UserDefaults.standard.set(new, forKey: "endpoint") }
                    Stepper("Fire after \(Int(delay)) s (lock the phone!)", value: $delay, in: 3...60, step: 1)
                }
                Section("Run all device tests in one go") {
                    Button("▶︎ ROUND 3: kill-app + Do-Not-Disturb tests (20 s, then 60 s apart)") { runSequence("round3", gap: 60) }
                        .font(.headline)
                    Button("▶︎ Round 2: T1, T3, T2, T1 (40 s apart)") { runSequence("round2", gap: 40) }
                    Button("▶︎ Full sequence T1–T6 (45 s apart)") { runSequence("all") }
                    Button("Show what the iPhone delivered (in Notification Center)") { logDelivered() }
                }
                Section("Schedule a local notification") {
                    Button("T1  two actions  (Approve / Deny)") { fire(Cat.two, "T1 two actions") }
                    Button("T2  four actions (A B C D)") { fire(Cat.four, "T2 four actions") }
                    Button("T3  text-input action") { fire(Cat.text, "T3 text input") }
                    Button("T4  authentication-required action") { fire(Cat.auth, "T4 auth action") }
                    Button("T5  foreground vs background action") { fire(Cat.fg, "T5 fg/bg") }
                    Button("T4b time-sensitive (needs entitlement; try with Focus on)") { fire(Cat.two, "T4b time-sensitive", level: .timeSensitive) }
                    Button("T6  no category (plain) — Announce Notifications / AirPods") { fire(nil, "T6 plain (AirPods announce?)") }
                }
                Section("Log (newest last) — read after each test") {
                    ForEach(Array(log.lines.enumerated()), id: \.offset) { Text($0.element).font(.system(size: 11, design: .monospaced)) }
                    Button("Clear log", role: .destructive) { log.clear() }
                }
            }
            .navigationTitle("Approval Hub M0 lab")
        }
        .onAppear { refreshAuth(); autoRun(); probeEndpoint(); logDelivered() }
    }

    // Launch-argument automation (works from `devicectl ... process launch` and from UI tests):
    //   -m0request 1            request notification permission at launch
    //   -m0fire two|four|text|auth|fg|plain|ts   schedule that notification
    //   -m0delay 8              seconds until it fires (default: the stepper value)
    //   -endpoint http://...    POST target for notification actions (T9)
    //   -m0bgpost 1             enqueue one background-session POST at launch (no notification needed)
    func autoRun() {
        let d = UserDefaults.standard
        if d.bool(forKey: "m0request") { request() }
        if d.bool(forKey: "m0bgpost") { NetLab.shared.selfTest(AppDelegate.defaultEndpoint ?? "https://example.com/") }
        if d.object(forKey: "m0delay") != nil { delay = max(1, d.double(forKey: "m0delay")) }
        guard let which = d.string(forKey: "m0fire") else { return }
        let map: [String: (String?, String, UNNotificationInterruptionLevel)] = [
            "two": (Cat.two, "T1 two actions", .active), "four": (Cat.four, "T2 four actions", .active),
            "text": (Cat.text, "T3 text input", .active), "auth": (Cat.auth, "T4 auth action", .active),
            "fg": (Cat.fg, "T5 fg/bg", .active), "plain": (nil, "T6 plain", .active),
            "ts": (Cat.two, "T4b time-sensitive", .timeSensitive),
        ]
        if let m = map[which] {
            // give the permission prompt a moment if it was just requested
            DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { fire(m.0, m.1, level: m.2) }
        }
    }

    /// One tap schedules a whole plan, `gap` seconds apart, starting in 20 s. Lock the phone right after tapping.
    /// Debounced: a second tap within 15 s is ignored (round 1 scheduled everything twice).
    func runSequence(_ name: String, gap: Double = 45) {
        guard Date().timeIntervalSince(lastSeq) > 15 else { Log.shared.add("IGNORED duplicate tap on \(name)"); return }
        lastSeq = Date()
        let all: [(String?, String)] = [(Cat.two, "T1 two actions"), (Cat.four, "T2 four actions"), (Cat.text, "T3 text input"),
                                         (Cat.auth, "T4 auth action"), (Cat.fg, "T5 fg/bg"), (nil, "T6 plain (no actions)")]
        let round2: [(String?, String)] = [(Cat.two, "R2-1 two actions"), (Cat.text, "R2-2 text input"),
                                            (Cat.four, "R2-3 four actions"), (Cat.two, "R2-4 two actions")]
        if name == "round3" {
            // R3-1: force-quit app + network from background action. R3-2/3: Focus (Do Not Disturb) break-through.
            let r3: [(String?, String, UNNotificationInterruptionLevel)] = [
                (Cat.two, "R3-1 killed-app action", .active),
                (Cat.two, "R3-2 NORMAL (expect silent in DND)", .active),
                (Cat.two, "R3-3 TIME-SENSITIVE (expect to break through DND)", .timeSensitive)]
            for (i, p) in r3.enumerated() { fire(p.0, p.1, level: p.2, after: 20 + gap * Double(i)) }
            Log.shared.add("SEQUENCE round3 started: 3 notifications, first in 20 s, then every \(Int(gap)) s")
            return
        }
        let plan = name == "round2" ? round2 : all
        for (i, p) in plan.enumerated() { fire(p.0, p.1, after: 20 + gap * Double(i)) }
        Log.shared.add("SEQUENCE \(name) started: \(plan.count) notifications, first in 20 s, then every \(Int(gap)) s")
    }
    /// What did the iPhone actually deliver (and when)? Notifications still in Notification Center.
    func logDelivered() {
        UNUserNotificationCenter.current().getDeliveredNotifications { ns in
            let f = DateFormatter(); f.dateFormat = "HH:mm:ss"
            for n in ns.sorted(by: { $0.date < $1.date }) { Log.shared.add("in-NC: \"\(n.request.content.title)\" delivered=\(f.string(from: n.date))") }
            if ns.isEmpty { Log.shared.add("in-NC: (none)") }
        }
    }
    /// Network diagnosis on every open: hostname vs raw IP vs a second hostname (separates DNS problems from "no connectivity").
    func probeEndpoint() {
        var targets = ["https://example.com/", "https://1.1.1.1/", "https://www.apple.com/"]
        if let ep = UserDefaults.standard.string(forKey: "endpoint"), !ep.isEmpty, !targets.contains(ep) { targets.insert(ep, at: 0) }
        for t in targets {
            guard let url = URL(string: t) else { continue }
            var req = URLRequest(url: url); req.httpMethod = "GET"; req.timeoutInterval = 8
            let t0 = Date()
            URLSession.shared.dataTask(with: req) { _, resp, err in
                let ms = Int(Date().timeIntervalSince(t0) * 1000)
                let ns = err as NSError?
                Log.shared.add("probe \(t) -> \((resp as? HTTPURLResponse)?.statusCode ?? -1) in \(ms) ms \(ns.map { "err=\($0.code) \($0.localizedDescription)" } ?? "")")
            }.resume()
        }
    }

    func request() {
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge]) { ok, err in
            Log.shared.add("permission granted=\(ok) err=\(err?.localizedDescription ?? "-")"); refreshAuth()
        }
    }
    func refreshAuth() {
        UNUserNotificationCenter.current().getNotificationSettings { s in
            let txt = "auth=\(s.authorizationStatus.rawValue) alert=\(s.alertSetting.rawValue) lockScreen=\(s.lockScreenSetting.rawValue) notifCenter=\(s.notificationCenterSetting.rawValue) sound=\(s.soundSetting.rawValue) timeSensitive=\(s.timeSensitiveSetting.rawValue) (0=notSupported 1=disabled 2=enabled)"
            Log.shared.add("settings: \(txt)")
            DispatchQueue.main.async { authStatus = txt }
        }
    }
    func fire(_ category: String?, _ title: String, level: UNNotificationInterruptionLevel = .active, after: Double? = nil) {
        let wait = after ?? delay
        let c = UNMutableNotificationContent()
        c.title = title; c.body = "Deploy build 4711 to prod? (M0 lab) — sent \(Date().formatted(date: .omitted, time: .standard))"
        c.sound = .default; c.interruptionLevel = level
        if let category { c.categoryIdentifier = category }
        let id = "\(title)-\(Int(Date().timeIntervalSince1970))"
        let req = UNNotificationRequest(identifier: id, content: c, trigger: UNTimeIntervalNotificationTrigger(timeInterval: wait, repeats: false))
        UNUserNotificationCenter.current().add(req) { e in Log.shared.add("scheduled \(id) in \(Int(wait))s err=\(e?.localizedDescription ?? "-")") }
    }
}
