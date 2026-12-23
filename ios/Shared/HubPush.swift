import Foundation

/// The `hub` object the server puts next to `aps` in every push (server/src/notify/apns.mjs).
struct HubPush: Equatable {
    var askId: String
    var nonce: String?
    var type: String?
    var risk: String?
    var resolved: Bool
    /// Minimal-content push (server HUB_PUSH_CONTENT=minimal): the alert is generic and the extension must fetch the text.
    var minimal: Bool
    /// The category the notification should have once the text is known (the push itself carries the open-only one).
    var intendedCategory: String?
    var reminder: Bool

    init?(userInfo: [AnyHashable: Any]) {
        guard let hub = userInfo["hub"] as? [String: Any], let id = hub["id"] as? String, id.hasPrefix("ask_") else { return nil }
        askId = id
        nonce = hub["nonce"] as? String
        type = hub["type"] as? String
        risk = hub["risk"] as? String
        resolved = (hub["resolved"] as? Bool) ?? false
        minimal = (hub["min"] as? Bool) ?? false
        intendedCategory = hub["category"] as? String
        reminder = (hub["reminder"] as? Bool) ?? false
    }
}

/// Notification categories. The ids must match what the hub sends in `aps.category`.
enum PushCategory {
    static let approval = "APPROVAL"               // low risk: approve / deny straight from the lock screen or the Watch
    static let approvalUnlock = "APPROVAL_UNLOCK"  // medium: approving needs the phone unlocked
    static let approvalHigh = "APPROVAL_HIGH"      // high: Deny only; approving means opening the app (Face ID)
    static let open = "ASK_OPEN"                   // choice / text / notice: open the app
    static let all = [approval, approvalUnlock, approvalHigh, open]
}

/// What a notification button means to the hub.
enum PushAction {
    static let allow = "allow"
    static let deny = "deny"

    /// (answer action, option id) for a button id, or nil for anything that is not an answer (default tap, dismiss).
    static func answer(forButton id: String) -> (action: String, optionId: String)? {
        switch id {
        case allow: return ("accept", "allow")
        case deny: return ("decline", "deny")
        default: return nil
        }
    }
}
