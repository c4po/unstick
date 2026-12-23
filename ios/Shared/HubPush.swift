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
    /// The account asked to be read to (AirPods): the notification text ends with what to say to Siri.
    var announce: Bool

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
        announce = (hub["announce"] as? Bool) ?? false
    }
}

/// Notification categories. The ids must match what the hub sends in `aps.category`.
enum PushCategory {
    static let approval = "APPROVAL"               // low risk: approve / deny straight from the lock screen or the Watch
    static let approvalUnlock = "APPROVAL_UNLOCK"  // medium: approving needs the phone unlocked
    static let approvalHigh = "APPROVAL_HIGH"      // high: Deny only; approving means opening the app (Face ID)
    static let open = "ASK_OPEN"                   // choice / notice: open the app (a short choice gets buttons from the extension)
    static let text = "ASK_TEXT"                   // free-text question: type or dictate the answer on the notification
    static let dynamicPrefix = "dyn."              // per-question categories the notification extension registers (button = option label)
    static let all = [approval, approvalUnlock, approvalHigh, open, text]
}

/// What a notification button means to the hub.
enum PushAction {
    static let allow = "allow"
    static let deny = "deny"
    /// The text-input action of an ASK_TEXT notification: the answer is the text the human typed or dictated.
    static let reply = "reply"
    /// A button made from a choice option: `opt:<option id>`.
    static let optionPrefix = "opt:"

    static func optionButton(_ optionId: String) -> String { optionPrefix + optionId }

    /// (answer action, option id) for a button id, or nil for anything that is not an answer (default tap, dismiss).
    static func answer(forButton id: String) -> (action: String, optionId: String)? {
        switch id {
        case allow: return ("accept", "allow")
        case deny: return ("decline", "deny")
        default:
            if id.hasPrefix(optionPrefix), id.count > optionPrefix.count { return ("accept", String(id.dropFirst(optionPrefix.count))) }
            return nil
        }
    }

    /// Which kind of ask a button may answer. A stale or forged button id must never answer the wrong kind of question.
    static func allowed(buttonId: String, forAskType type: String?) -> Bool {
        switch buttonId {
        case allow, deny: return type == nil || type == "approval"   // an older push without a type is still an approval
        case reply: return type == "text"
        default: return buttonId.hasPrefix(optionPrefix) && type == "choice"
        }
    }
}
