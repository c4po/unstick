import Foundation
import UserNotifications

/// What a tap on a notification (or one of its buttons) means. Pure, so it can be tested without the notification centre.
enum NotificationRoute: Equatable {
    case open(askId: String)                              // body tap: show the ask
    case answer(push: HubPush, buttonId: String)          // Approve / Deny / a choice option pressed
    case answerText(push: HubPush, text: String)          // the text-input action of a free-text question
    case ignore(reason: String)
}

enum NotificationRouter {
    static func route(actionIdentifier: String, userInfo: [AnyHashable: Any], userText: String? = nil) -> NotificationRoute {
        guard let push = HubPush(userInfo: userInfo) else { return .ignore(reason: "not an Unstick notification") }
        switch actionIdentifier {
        case UNNotificationDefaultActionIdentifier: return .open(askId: push.askId)
        case UNNotificationDismissActionIdentifier: return .ignore(reason: "dismissed")
        case PushAction.reply:
            guard PushAction.allowed(buttonId: PushAction.reply, forAskType: push.type) else { return .ignore(reason: "reply does not fit a \(push.type ?? "?") question") }
            let text = (userText ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            return text.isEmpty ? .ignore(reason: "empty reply") : .answerText(push: push, text: text)
        default:
            guard PushAction.answer(forButton: actionIdentifier) != nil else { return .ignore(reason: "unknown action \(actionIdentifier)") }
            // a stale or forged button id must never answer the wrong kind of question
            guard PushAction.allowed(buttonId: actionIdentifier, forAskType: push.type) else { return .ignore(reason: "\(actionIdentifier) does not fit a \(push.type ?? "?") question") }
            return .answer(push: push, buttonId: actionIdentifier)
        }
    }
}
