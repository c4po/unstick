import UserNotifications
import os

/// Minimal-content pushes carry only an ask id and a generic line (so Apple never sees the command). Here the real text is fetched from the
/// user's own hub and the notification gets its real buttons. If that fails for any reason the generic notification is shown
/// as it is: it only offers "open", never a blind Approve.
final class NotificationService: UNNotificationServiceExtension {
    private let log = Logger(subsystem: "com.bonesoul.unstick", category: "nse")
    private let lock = NSLock()
    private var handler: ((UNNotificationContent) -> Void)?
    private var best: UNNotificationContent?

    override func didReceive(_ request: UNNotificationRequest, withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void) {
        lock.withLock { handler = contentHandler; best = request.content }
        Task {
            let (content, outcome) = await PushContentBuilder(registerCategory: Self.register).build(request.content)
            log.info("nse outcome=\(String(describing: outcome), privacy: .public)")
            finish(Self.annotated(content, outcome))
        }
    }

    /// Adds one per-question category to the ones already registered (F26: never replace the set), keeping at most a dozen of them.
    private static let maxDynamicCategories = 12
    private static func register(_ category: UNNotificationCategory) async {
        let center = UNUserNotificationCenter.current()
        var kept = await center.notificationCategories().filter { $0.identifier != category.identifier }
        let dynamic = kept.filter { $0.identifier.hasPrefix(PushCategory.dynamicPrefix) }
        for old in dynamic.prefix(max(0, dynamic.count - (maxDynamicCategories - 1))) { kept.remove(old) }
        kept.insert(category)
        center.setNotificationCategories(kept)
    }

    /// Development builds say on the notification itself why the text could not be fetched; release builds stay silent.
    private static func annotated(_ content: UNNotificationContent, _ outcome: PushContentBuilder.Outcome) -> UNNotificationContent {
        #if DEBUG
        if outcome != .rendered, outcome != .notMinimal, let m = content.mutableCopy() as? UNMutableNotificationContent {
            m.subtitle = "⚠︎ \(outcome)"
            return m
        }
        #endif
        return content
    }

    /// iOS is about to kill the extension: deliver the best we have (the generic alert, or the finished text).
    override func serviceExtensionTimeWillExpire() {
        log.info("nse time expired")
        finish(nil)
    }

    private func finish(_ content: UNNotificationContent?) {
        let (h, c): (((UNNotificationContent) -> Void)?, UNNotificationContent?) = lock.withLock {
            defer { handler = nil }
            return (handler, content ?? best)
        }
        if let h, let c { h(c) }
    }
}
