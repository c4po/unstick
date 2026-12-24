import Foundation
import UIKit
@preconcurrency import UserNotifications

/// Owns the notification centre: categories (merged, F26/D13), permission, and what happens when the human taps.
///
/// Main-actor isolated ON PURPOSE. The delegate methods below are `async`; if the class is not isolated, Swift runs them
/// on a background thread and then calls UserNotifications' completion handler from that thread, and UIKit asserts
/// "Call must be made on main thread" - the app crashed after EVERY notification tap or button (device crash logs, 2026-12-23).
@MainActor
final class NotificationCoordinator: NSObject, UNUserNotificationCenterDelegate {
    static let shared = NotificationCoordinator()

    /// F26: `setNotificationCategories` REPLACES the whole set. Always merge with what is already registered (a future
    /// notification extension registers per-ask categories), otherwise taps on those notifications reach nobody.
    nonisolated func registerCategories() {   // its callbacks arrive on a background queue
        let center = UNUserNotificationCenter.current()
        let ours = Self.categories()
        let ourIds = Set(ours.map(\.identifier))
        center.getNotificationCategories { existing in
            let kept = existing.filter { !ourIds.contains($0.identifier) }
            center.setNotificationCategories(kept.union(ours))
        }
    }

    nonisolated static func categories() -> Set<UNNotificationCategory> {
        let allow = UNNotificationAction(identifier: PushAction.allow, title: String(localized: "批准"), options: [])
        let allowUnlocked = UNNotificationAction(identifier: PushAction.allow, title: String(localized: "批准"), options: [.authenticationRequired])
        let deny = UNNotificationAction(identifier: PushAction.deny, title: String(localized: "拒绝"), options: [.destructive])
        let reply = UNTextInputNotificationAction(identifier: PushAction.reply, title: String(localized: "回答"), options: [], textInputButtonTitle: String(localized: "发送"), textInputPlaceholder: String(localized: "说出或输入你的回答"))
        return [
            UNNotificationCategory(identifier: PushCategory.approval, actions: [allow, deny], intentIdentifiers: [], options: []),
            UNNotificationCategory(identifier: PushCategory.approvalUnlock, actions: [allowUnlocked, deny], intentIdentifiers: [], options: []),
            // High risk: approving is only possible in the app (Face ID). Denying is always safe, so it stays one tap.
            UNNotificationCategory(identifier: PushCategory.approvalHigh, actions: [deny], intentIdentifiers: [], options: []),
            UNNotificationCategory(identifier: PushCategory.open, actions: [], intentIdentifiers: [], options: []),
            // Free text: on the Watch the action opens the system input (dictation, scribble or keyboard); on the iPhone an inline field.
            UNNotificationCategory(identifier: PushCategory.text, actions: [reply], intentIdentifiers: [], options: []),
        ]
    }

    func requestAuthorization() async -> Bool {
        let ok = (try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge])) ?? false
        if ok { UIApplication.shared.registerForRemoteNotifications() }
        return ok
    }

    // MARK: UNUserNotificationCenterDelegate

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        let push = HubPush(userInfo: notification.request.content.userInfo)
        Log.event("willPresent ask=\(push?.askId ?? "-") resolved=\(push?.resolved ?? false)")
        Task { await AppModel.shared.refresh() }
        if push?.resolved == true { return [.list] }   // the quiet "handled elsewhere" replacement
        return [.banner, .list, .sound]
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let typed = (response as? UNTextInputNotificationResponse)?.userText
        let route = NotificationRouter.route(actionIdentifier: response.actionIdentifier, userInfo: response.notification.request.content.userInfo, userText: typed)
        Log.event("didReceive action=\(response.actionIdentifier) route=\(route)")
        switch route {
        case .open(let id):
            AppModel.shared.openAsk(id)
        case .answer(let push, let buttonId):
            // Approve / Deny pressed on the notification (lock screen, banner, or the Watch).
            await AppModel.shared.answerFromNotification(push, buttonId: buttonId)
        case .answerText(let push, let text):
            await AppModel.shared.answerTextFromNotification(push, text: text)
        case .ignore:
            break
        }
    }
}
