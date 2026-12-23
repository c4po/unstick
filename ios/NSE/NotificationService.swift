import UserNotifications
import os

/// Minimal-content pushes carry only an ask id and a generic line (DESIGN F12/E1/F16). Here the real text is fetched from the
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
            let (content, outcome) = await PushContentBuilder().build(request.content)
            log.info("nse outcome=\(String(describing: outcome), privacy: .public)")
            finish(Self.annotated(content, outcome))
        }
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
