import UserNotifications

// Placeholder: M2 fetches the ask's content from the hub here (minimal-payload push, DESIGN F12/F16)
// and sets the per-ask action buttons. For now the notification passes through unchanged.
final class NotificationService: UNNotificationServiceExtension {
    override func didReceive(_ request: UNNotificationRequest, withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void) {
        contentHandler(request.content)
    }
}
