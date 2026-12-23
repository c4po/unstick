import Foundation
import UIKit
import UserNotifications

/// Owns the notification centre: categories (merged, F26/D13), permission, and what happens when the human taps.
final class NotificationCoordinator: NSObject, UNUserNotificationCenterDelegate {
    static let shared = NotificationCoordinator()

    /// F26: `setNotificationCategories` REPLACES the whole set. Always merge with what is already registered (a future
    /// notification extension registers per-ask categories), otherwise taps on those notifications reach nobody.
    func registerCategories() {
        let center = UNUserNotificationCenter.current()
        let ours = Self.categories()
        let ourIds = Set(ours.map(\.identifier))
        center.getNotificationCategories { existing in
            let kept = existing.filter { !ourIds.contains($0.identifier) }
            center.setNotificationCategories(kept.union(ours))
        }
    }

    static func categories() -> Set<UNNotificationCategory> {
        let allow = UNNotificationAction(identifier: PushAction.allow, title: "批准", options: [])
        let allowUnlocked = UNNotificationAction(identifier: PushAction.allow, title: "批准", options: [.authenticationRequired])
        let deny = UNNotificationAction(identifier: PushAction.deny, title: "拒绝", options: [.destructive])
        return [
            UNNotificationCategory(identifier: PushCategory.approval, actions: [allow, deny], intentIdentifiers: [], options: []),
            UNNotificationCategory(identifier: PushCategory.approvalUnlock, actions: [allowUnlocked, deny], intentIdentifiers: [], options: []),
            // High risk: approving is only possible in the app (Face ID). Denying is always safe, so it stays one tap.
            UNNotificationCategory(identifier: PushCategory.approvalHigh, actions: [deny], intentIdentifiers: [], options: []),
            UNNotificationCategory(identifier: PushCategory.open, actions: [], intentIdentifiers: [], options: []),
        ]
    }

    func requestAuthorization() async -> Bool {
        let ok = (try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge])) ?? false
        if ok { await MainActor.run { UIApplication.shared.registerForRemoteNotifications() } }
        return ok
    }

    // MARK: UNUserNotificationCenterDelegate

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        let push = HubPush(userInfo: notification.request.content.userInfo)
        Log.event("willPresent ask=\(push?.askId ?? "-") resolved=\(push?.resolved ?? false)")
        await MainActor.run { Task { await AppModel.shared.refresh() } }
        if push?.resolved == true { return [.list] }   // the quiet "handled elsewhere" replacement
        return [.banner, .list, .sound]
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let route = NotificationRouter.route(actionIdentifier: response.actionIdentifier, userInfo: response.notification.request.content.userInfo)
        Log.event("didReceive action=\(response.actionIdentifier) route=\(route)")
        switch route {
        case .open(let id):
            await MainActor.run { AppModel.shared.openAsk(id) }
        case .answer(let push, let buttonId):
            // Approve / Deny pressed on the notification (lock screen, banner, or the Watch).
            await AppModel.shared.answerFromNotification(push, buttonId: buttonId)
        case .ignore:
            break
        }
    }
}
