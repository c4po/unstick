import Foundation
import UserNotifications

/// What a tap on a notification (or one of its buttons) means. Pure, so it can be tested without the notification centre.
enum NotificationRoute: Equatable {
    case open(askId: String)                              // body tap: show the ask
    case answer(push: HubPush, buttonId: String)          // Approve / Deny pressed
    case ignore(reason: String)
}

enum NotificationRouter {
    static func route(actionIdentifier: String, userInfo: [AnyHashable: Any]) -> NotificationRoute {
        guard let push = HubPush(userInfo: userInfo) else { return .ignore(reason: "not an Unstick notification") }
        switch actionIdentifier {
        case UNNotificationDefaultActionIdentifier: return .open(askId: push.askId)
        case UNNotificationDismissActionIdentifier: return .ignore(reason: "dismissed")
        default:
            return PushAction.answer(forButton: actionIdentifier) != nil
                ? .answer(push: push, buttonId: actionIdentifier)
                : .ignore(reason: "unknown action \(actionIdentifier)")
        }
    }
}
