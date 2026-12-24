import Foundation
import UIKit
import UserNotifications

/// All app state. Main-actor isolated; the network and the queue do their work off it.
@MainActor
final class AppModel: ObservableObject {
    static let shared = AppModel()

    enum Phase { case loading, needsSetup, ready }

    @Published var phase: Phase = .loading
    @Published var asks: [Ask] = []
    @Published var cache: [String: Ask] = [:]
    @Published var hubURL: URL?
    @Published var hubId: String?
    @Published var error: String?
    /// The text of the "cannot reach the server" message while it is the one shown, so a later success can clear exactly that.
    private var connectionErrorText: String?
    @Published var busy = false
    @Published var apnsToken: String?
    @Published var tokenRegistered = false
    @Published var notificationStatus: UNAuthorizationStatus = .notDetermined
    @Published var queueCount = 0
    /// Navigation lives here, not in a view, so a tap that arrives before the list exists (cold start) is not lost.
    @Published var navPath: [String] = []
    @Published var showSettings = false
    @Published var newAccount: RegisterResponse?
    @Published var lastSync: Date?
    /// The account as the hub sees it: keys, devices, pause/away. Loaded when the settings screens open.
    @Published var account: MeResponse?
    /// A secret the human has to copy now (new or rotated key); the hub never shows it again.
    @Published var issuedKey: IssuedKey?
    /// Errors of account actions are shown next to those actions, not in the ask list.
    @Published var accountError: String?
    /// The outcome of the last "send a test request", shown next to the buttons.
    @Published var testRequestNote: String?

    let queue: AnswerQueue
    private var credential: String?
    private let defaults: UserDefaults

    #if DEBUG
    static let apnsEnv = "sandbox"       // a development-signed build gets sandbox tokens
    #else
    static let apnsEnv = "production"
    #endif

    init(queue: AnswerQueue = AnswerQueue(fileURL: AnswerQueue.defaultURL()), defaults: UserDefaults = .standard) {
        self.queue = queue
        self.defaults = defaults
    }

    var client: HubClient? {
        guard let hubURL, let credential else { return nil }
        return HubClient(baseURL: hubURL, credential: credential)
    }

    // MARK: lifecycle

    func bootstrap() async {
        Log.event("bootstrap")
        #if DEBUG
        // UI tests (ios/scripts/ui-test.mjs) start the app already signed in to a throw-away hub.
        let env = ProcessInfo.processInfo.environment
        if let u = env["UNSTICK_UITEST_URL"], let c = env["UNSTICK_UITEST_CRED"], let url = URL(string: u) {
            let me = try? await HubClient(baseURL: url, credential: c).me()
            store(url: url, credential: c, hubId: me?.hubId ?? "")
        }
        #endif
        if let s = defaults.string(forKey: "hubURL"), let u = URL(string: s), let c = Keychain.get(SharedConfig.credentialAccount) {
            hubURL = u
            credential = c
            SharedConfig.save(url: u)   // installs from before the notification extension existed do not have it yet
            hubId = defaults.string(forKey: "hubId")
            phase = .ready
            await refreshNotificationStatus()
            await sync()
        } else {
            phase = .needsSetup
        }
    }

    /// Everything that should be true whenever the app comes to the front.
    func sync() async {
        await flushQueue()
        await refresh()
        await registerTokenIfNeeded()
    }

    // MARK: account

    func createAccount(urlText: String, registerToken: String) async {
        guard let url = HubClient.normalizeURL(urlText) else { error = String(localized: "服务器地址不对"); return }
        await run {
            let c = HubClient(baseURL: url, credential: nil)
            let r = try await c.register(deviceName: UIDevice.current.name, apnsToken: self.apnsToken, apnsEnv: Self.apnsEnv, registerToken: registerToken)
            self.store(url: url, credential: r.device.credential, hubId: r.hubId)
            self.tokenRegistered = self.apnsToken != nil
            self.newAccount = r
        }
        if phase == .ready { await afterSetup() }
    }

    func connect(urlText: String, credential: String) async {
        guard let url = HubClient.normalizeURL(urlText) else { error = String(localized: "服务器地址不对"); return }
        let cred = credential.trimmingCharacters(in: .whitespacesAndNewlines)
        guard cred.hasPrefix("dvc_") else { error = String(localized: "设备凭证以 dvc_ 开头"); return }
        await run {
            let me = try await HubClient(baseURL: url, credential: cred).me()
            self.store(url: url, credential: cred, hubId: me.hubId)
        }
        if phase == .ready { await afterSetup() }
    }

    func disconnect() async {
        Keychain.delete(SharedConfig.credentialAccount)
        SharedConfig.clear()
        defaults.removeObject(forKey: "hubURL")
        defaults.removeObject(forKey: "hubId")
        credential = nil
        hubURL = nil
        hubId = nil
        asks = []
        cache = [:]
        account = nil
        issuedKey = nil
        accountError = nil
        tokenRegistered = false
        await queue.clear()
        queueCount = 0
        phase = .needsSetup
    }

    private func store(url: URL, credential: String, hubId: String) {
        _ = Keychain.set(credential, for: SharedConfig.credentialAccount)
        SharedConfig.save(url: url)
        defaults.set(url.absoluteString, forKey: "hubURL")
        defaults.set(hubId, forKey: "hubId")
        self.credential = credential
        self.hubURL = url
        self.hubId = hubId
        self.phase = .ready
    }

    private func afterSetup() async {
        _ = await NotificationCoordinator.shared.requestAuthorization()
        await refreshNotificationStatus()
        await sync()
    }

    // MARK: push token

    func onToken(_ hex: String) {
        apnsToken = hex
        tokenRegistered = false
        Task { await registerTokenIfNeeded() }
    }

    func registerTokenIfNeeded() async {
        guard let client, let token = apnsToken, !tokenRegistered else { return }
        do {
            try await client.setApnsToken(token, env: Self.apnsEnv, name: UIDevice.current.name)
            tokenRegistered = true
        } catch {
            self.error = String(localized: "推送注册失败：\(error.localizedDescription)")
        }
    }

    func refreshNotificationStatus() async {
        notificationStatus = await UNUserNotificationCenter.current().notificationSettings().authorizationStatus
        if notificationStatus == .authorized || notificationStatus == .provisional {
            UIApplication.shared.registerForRemoteNotifications()
        }
    }

    // MARK: asks

    func refresh() async {
        guard let client else { return }
        do {
            let list = try await client.pending()
            asks = list.sorted { ($0.createdAt ?? "") > ($1.createdAt ?? "") }
            for a in list { cache[a.id] = a }
            lastSync = Date()
            // a connection problem goes away by itself once the hub answers again; other messages stay until dismissed
            if let shown = connectionErrorText, error == shown { error = nil }
            connectionErrorText = nil
        } catch let e as HubError where e.isUnauthorized {
            error = String(localized: "设备凭证已失效，请断开后重新连接")
        } catch {
            let text = String(localized: "无法连接服务器：\(error.localizedDescription)")
            connectionErrorText = text
            self.error = text
        }
    }

    func load(_ id: String) async {
        guard let client else { return }
        if let a = try? await client.ask(id) { cache[id] = a }
    }

    func openAsk(_ id: String) {
        Log.event("openAsk \(id) phase=\(phase) path=\(navPath.count)")
        showSettings = false
        navPath = [id]
        Task { await refresh(); await load(id) }
    }

    func ask(_ id: String) -> Ask? { cache[id] ?? asks.first { $0.id == id } }

    /// The human answered. Queue first (so a tap is never lost), then deliver.
    @discardableResult
    func submit(askId: String, nonce: String, action: String, optionId: String?, text: String? = nil, via: String) async -> [DeliveryResult] {
        await queue.enqueue(askId: askId, nonce: nonce, action: action, optionId: optionId, text: text, via: via)
        queueCount = await queue.count
        let results = await flushQueue()
        Log.event("submit ask=\(askId) action=\(action) via=\(via) results=\(results)")
        await load(askId)
        await refresh()
        return results
    }

    @discardableResult
    func flushQueue() async -> [DeliveryResult] {
        guard let client else { return [] }
        let results = await BackgroundTime.run("flush answers") { await self.queue.flush(using: client) }
        queueCount = await queue.count
        return results
    }

    // MARK: notification entry points

    func answerFromNotification(_ push: HubPush, buttonId: String) async {
        guard credential != nil, let nonce = push.nonce, let (action, optionId) = PushAction.answer(forButton: buttonId) else { return }
        let results = await submit(askId: push.askId, nonce: nonce, action: action, optionId: optionId, via: "notification")
        await reportRefusals(results, push: push)
    }

    /// The human typed or dictated the answer to a free-text question on the notification (the Watch's text input, or inline on the iPhone).
    func answerTextFromNotification(_ push: HubPush, text: String) async {
        guard credential != nil, let nonce = push.nonce else { return }
        let results = await submit(askId: push.askId, nonce: nonce, action: "accept", optionId: nil, text: text, via: "notification")
        await reportRefusals(results, push: push)
    }

    /// An answer given on a notification has no screen to show an error on. If the hub refuses it for good (too long, wrong
    /// nonce…), say so with a local notification that opens the ask, instead of letting the answer vanish silently.
    private func reportRefusals(_ results: [DeliveryResult], push: HubPush) async {
        for case .rejected(let id, let code) in results where id == push.askId {
            let c = UNMutableNotificationContent()
            c.title = String(localized: "回答没有送达")
            c.body = String(localized: "服务器拒绝了这个回答（\(code)）。点开重新回答。")
            c.userInfo = ["hub": ["v": 1, "id": push.askId, "type": push.type ?? "text", "resolved": true]]
            let req = UNNotificationRequest(identifier: "refused-\(push.askId)", content: c, trigger: UNTimeIntervalNotificationTrigger(timeInterval: 1, repeats: false))
            try? await UNUserNotificationCenter.current().add(req)
        }
    }

    func sendReceipt(_ askId: String, kind: String) async {
        try? await client?.receipt(askId, kind: kind)
    }

    // MARK: account management (keys, pause/away, devices)

    func refreshAccount() async {
        guard let client else { return }
        do { account = try await client.me() }
        catch let e as HubError where e.isUnauthorized { accountError = String(localized: "设备凭证已失效，请断开后重新连接") }
        catch { accountError = String(localized: "读取账号失败：\(error.localizedDescription)") }
    }

    /// Runs one account action, then re-reads the account so the screen shows what the hub now says.
    @discardableResult
    private func perform(_ work: (HubClient) async throws -> Void) async -> Bool {
        guard let client else { return false }
        busy = true
        accountError = nil
        defer { busy = false }
        do {
            try await work(client)
            await refreshAccount()
            return true
        } catch {
            accountError = error.localizedDescription
            return false
        }
    }

    func createKey(name: String, scope: String) async -> Bool {
        let hub = hubId ?? ""
        return await perform { client in
            let k = try await client.createKey(name: name.trimmingCharacters(in: .whitespacesAndNewlines), scope: scope)
            self.issuedKey = IssuedKey(secret: k, hubId: hub, rotated: false)
        }
    }

    func rotateKey(_ key: KeyInfo) async {
        let hub = hubId ?? ""
        await perform { client in
            let k = try await client.rotateKey(key.id)
            self.issuedKey = IssuedKey(secret: k, hubId: hub, rotated: true)
        }
    }

    func setKeyPaused(_ key: KeyInfo, _ paused: Bool) async { await perform { _ = try await $0.pauseKey(key.id, paused: paused) } }

    func revokeKey(_ key: KeyInfo) async -> Bool { await perform { try await $0.revokeKey(key.id) } }

    func setAccountPaused(_ paused: Bool) async { await perform { try await $0.setPaused(paused) } }

    func setAway(_ away: Bool, hours: Int? = nil) async { await perform { try await $0.setAway(away, forSeconds: hours.map { $0 * 3600 }) } }

    func setAnnounce(_ on: Bool) async { await perform { try await $0.setAnnounce(on) } }

    /// "Send a test request": a sample ask arrives like a real one (push, Watch, the list). The result is shown next to the button.
    func sendTestRequest(_ type: String) async {
        testRequestNote = nil
        var result: TestRequestResult?
        let ok = await perform { result = try await $0.sendTestRequest(type: type, language: Self.interfaceLanguage) }
        guard ok, let result else { return }
        testRequestNote = result.deduplicated == true ? String(localized: "已经有一条测试请求在等你回答了。") : String(localized: "已发送，几秒内会收到通知；也可以直接在列表里打开。")
        await sync()
    }

    /// "zh" when the app is showing Chinese, otherwise "en": what language the hub should write the sample request in.
    static var interfaceLanguage: String {
        (Bundle.main.preferredLocalizations.first ?? "en").lowercased().hasPrefix("zh") ? "zh" : "en"
    }

    func removeDevice(_ device: DeviceInfo) async { await perform { try await $0.removeDevice(device.id) } }

    /// Irreversible: the hub deletes the account and everything under it. Afterwards this phone forgets it too.
    func deleteAccount() async -> Bool {
        let ok = await perform { try await $0.deleteAccount() }
        if ok { await disconnect() }
        return ok
    }

    // MARK: diagnostics (D12)

    func diagnose() async -> [String] {
        guard let url = hubURL else { return [String(localized: "没有配置服务器")] }
        var lines = [String(localized: "服务器：\(url.absoluteString)")]
        let started = Date()
        do { try await HubClient(baseURL: url, credential: nil).health(); lines.append(String(localized: "✓ 服务器可达（\(Int(Date().timeIntervalSince(started) * 1000)) ms）")) }
        catch { lines.append(String(localized: "✗ 服务器不可达：\(error.localizedDescription)")) }
        if let c = client {
            do { let me = try await c.me(); lines.append(me.paused ? String(localized: "✓ 凭证有效（账号 \(me.hubId)，已暂停）") : String(localized: "✓ 凭证有效（账号 \(me.hubId)）")) }
            catch { lines.append(String(localized: "✗ 凭证检查失败：\(error.localizedDescription)")) }
        }
        lines.append(String(localized: "通知权限：\(notificationStatus.label)"))
        lines.append(apnsToken == nil ? String(localized: "✗ 还没有拿到推送 token") : (tokenRegistered ? String(localized: "✓ 推送 token 已登记到服务器") : String(localized: "… 推送 token 尚未登记")))
        lines.append(String(localized: "待发送的答案：\(queueCount)"))
        return lines
    }

    // MARK: helpers

    private func run(_ work: () async throws -> Void) async {
        busy = true
        error = nil
        defer { busy = false }
        do { try await work() } catch { self.error = error.localizedDescription }
    }
}

extension UNAuthorizationStatus {
    var label: String {
        switch self {
        case .authorized: return String(localized: "已允许")
        case .provisional: return String(localized: "临时允许")
        case .ephemeral: return String(localized: "临时")
        case .denied: return String(localized: "已拒绝（到系统设置里打开）")
        default: return String(localized: "尚未询问")
        }
    }
}

/// F27: an action tapped on a locked phone gets little time and a slow network. Ask iOS to keep us alive while we deliver.
enum BackgroundTime {
    private final class Box { var id = UIBackgroundTaskIdentifier.invalid }

    @MainActor
    static func run<T>(_ name: String, _ work: () async -> T) async -> T {
        let box = Box()
        box.id = UIApplication.shared.beginBackgroundTask(withName: name) {
            UIApplication.shared.endBackgroundTask(box.id)
            box.id = .invalid
        }
        defer {
            if box.id != .invalid { UIApplication.shared.endBackgroundTask(box.id) }
        }
        return await work()
    }
}
