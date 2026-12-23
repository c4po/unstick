import UserNotifications

// M0 lab Notification Service Extension (remote-push tests T8; needs a paid developer account).
// Question it answers: can an NSE choose the notification's category AT DELIVERY TIME, so one app can show
// different action buttons per request (Approve/Deny vs. A/B/C/D) from a remote push?
//
// iOS requires categories to be registered with UNUserNotificationCenter before they are used. This NSE
// (a) logs that it ran, (b) registers a category built from the push payload ("m0_actions": ["id:Title", ...]),
// (c) then sets content.categoryIdentifier to it. Whether (b)+(c) take effect for THIS notification is what T8 measures.
// The push payload needs "mutable-content": 1.
final class NotificationService: UNNotificationServiceExtension {
    var handler: ((UNNotificationContent) -> Void)?
    var best: UNMutableNotificationContent?

    override func didReceive(_ request: UNNotificationRequest, withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void) {
        handler = contentHandler
        best = (request.content.mutableCopy() as? UNMutableNotificationContent)
        guard let content = best else { return contentHandler(request.content) }
        let center = UNUserNotificationCenter.current()

        let tag = "[NSE ran] "
        if let specs = request.content.userInfo["m0_actions"] as? [String], !specs.isEmpty {
            let actions = specs.map { s -> UNNotificationAction in
                let parts = s.split(separator: ":", maxSplits: 1).map(String.init)
                return UNNotificationAction(identifier: parts[0], title: parts.count > 1 ? parts[1] : parts[0], options: [])
            }
            let id = "m0.dyn.\(abs(specs.joined().hashValue))"
            let cat = UNNotificationCategory(identifier: id, actions: actions, intentIdentifiers: [])
            center.getNotificationCategories { existing in
                center.setNotificationCategories(existing.union([cat]))
                content.categoryIdentifier = id
                content.title = tag + content.title
                self.handler?(content)
            }
            return
        }
        content.title = tag + content.title
        contentHandler(content)
    }

    override func serviceExtensionTimeWillExpire() {
        if let h = handler, let c = best { h(c) }
    }
}
