import CryptoKit
import Foundation
import UserNotifications

/// Where the notification extension finds the hub: the same keychain group the app keeps its credentials in.
enum SharedConfig {
    static let urlAccount = "hub-url"
    static let credentialAccount = "device-credential"

    static func save(url: URL) { _ = Keychain.set(url.absoluteString, for: urlAccount) }
    static func clear() { Keychain.delete(urlAccount) }

    static func load() -> (url: URL, credential: String)? {
        guard let u = Keychain.get(urlAccount), let url = URL(string: u), let credential = Keychain.get(credentialAccount) else { return nil }
        return (url, credential)
    }
}

/// Turns a minimal-content push (generic alert, open-only category) into the real notification, by fetching the ask from the
/// hub with the device credential. Runs inside the notification service extension, so it must be quick, must never throw,
/// and must fail SAFE:
///   * anything unexpected -> the generic notification is delivered untouched (open-only: no Approve button on content the
///     human cannot see);
///   * only a successfully fetched, still-pending ask for THIS push upgrades the category to the one the hub intended.
struct PushContentBuilder {
    var config: () -> (url: URL, credential: String)? = SharedConfig.load
    var session: URLSession = PushContentBuilder.defaultSession
    var language: String = NotificationRenderer.language()
    /// Registers a per-question category with the notification centre (the extension passes the real one; tests pass a recorder).
    var registerCategory: (UNNotificationCategory) async -> Void = { _ in }

    /// No waiting for connectivity: the extension has about 30 s in total and a stale generic alert is better than none.
    static let defaultSession: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.waitsForConnectivity = false
        c.timeoutIntervalForRequest = 15
        c.timeoutIntervalForResource = 20
        return URLSession(configuration: c)
    }()

    enum Outcome: Equatable {
        case notMinimal            // a full-content push, a resolved replacement, or not ours: nothing to do
        case noCredentials
        case fetchFailed(String)
        case notPending            // answered/expired in the meantime: the "handled" replacement push will tidy it
        case mismatch              // the hub returned a different ask than the push named
        case rendered
    }

    func build(_ original: UNNotificationContent) async -> (content: UNNotificationContent, outcome: Outcome) {
        guard let push = HubPush(userInfo: original.userInfo), push.minimal, !push.resolved else { return (original, .notMinimal) }
        guard let cfg = config() else { return (original, .noCredentials) }
        let ask: Ask
        do {
            ask = try await HubClient(baseURL: cfg.url, credential: cfg.credential, session: session).ask(push.askId)
        } catch {
            return (original, .fetchFailed(String(describing: (error as? HubError)?.code ?? error.localizedDescription)))
        }
        guard ask.id == push.askId else { return (original, .mismatch) }
        guard ask.isPending else { return (original, .notPending) }
        guard let mutable = original.mutableCopy() as? UNMutableNotificationContent else { return (original, .fetchFailed("not mutable")) }

        let alert = NotificationRenderer.alert(for: ask, language: language, reminder: push.reminder, announce: push.announce)
        mutable.title = alert.title
        mutable.subtitle = alert.subtitle
        mutable.body = alert.body
        mutable.threadIdentifier = ask.origin?.keyName ?? "asks"
        if let category = push.intendedCategory, PushCategory.all.contains(category) {
            mutable.categoryIdentifier = category
        }
        // A short, low-risk choice becomes real buttons (Watch: the labels are the answers). Anything else stays "open".
        if let dynamic = Self.choiceCategory(for: ask) {
            await registerCategory(dynamic)
            mutable.categoryIdentifier = dynamic.identifier
        }
        return (mutable, .rendered)
    }

    static let maxChoiceButtons = 3
    static let maxButtonTitle = 14

    /// Buttons for a choice question, or nil when it should just open the app: more than three options (the Watch shows
    /// two without scrolling), multi-select, or anything above low risk.
    static func choiceCategory(for ask: Ask) -> UNNotificationCategory? {
        guard ask.type == "choice", ask.risk == "low", ask.spec?.multi != true, let options = ask.options,
              (2...maxChoiceButtons).contains(options.count), options.allSatisfy({ !$0.id.isEmpty && !$0.label.isEmpty }) else { return nil }
        let titled = options.map { (id: $0.id, title: NotificationRenderer.one($0.label, maxButtonTitle), danger: $0.style == "danger") }
        let key = titled.map { "\($0.id)\u{1F}\($0.title)" }.joined(separator: "\u{1E}")
        let digest = SHA256.hash(data: Data(key.utf8)).prefix(8).map { String(format: "%02x", $0) }.joined()
        let actions = titled.map { UNNotificationAction(identifier: PushAction.optionButton($0.id), title: $0.title, options: $0.danger ? [.destructive] : []) }
        return UNNotificationCategory(identifier: PushCategory.dynamicPrefix + digest, actions: actions, intentIdentifiers: [], options: [])
    }
}
