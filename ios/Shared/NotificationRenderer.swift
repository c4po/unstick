import Foundation

/// The text of a request notification, built from the ask the extension fetched from the hub.
///
/// This is a port of server/src/render.mjs + `alertFor` in server/src/notify/apns.mjs, and says exactly the same thing: the
/// hub's `HUB_PUSH_CONTENT=full` mode puts these strings in the push, the minimal mode lets the phone build them. A golden
/// file made by the hub's own code (ios/scripts/make-render-golden.mjs) is checked in ios/Tests/RendererTests.swift.
enum NotificationRenderer {
    struct Alert: Equatable {
        var title: String
        var subtitle: String
        var body: String
    }

    private struct Strings {
        var risk: [String: String]
        var type: [String: String]
        var reminder: String
        var highHint: String
        var more: (Int) -> String
    }

    private static let icon = ["low": "🟢", "medium": "🟡", "high": "🔴"]

    private static let zh = Strings(
        risk: ["low": "低风险", "medium": "中风险", "high": "高风险"],
        type: ["choice": "请选择", "text": "请输入", "notify": "通知", "approval": ""],
        reminder: "仍在等待你的决定",
        highHint: "🔒 高风险：可直接拒绝；批准要在 iPhone 上用 Face ID",
        more: { "…还有 \($0) 项" })

    private static let en = Strings(
        risk: ["low": "Low risk", "medium": "Medium risk", "high": "High risk"],
        type: ["choice": "Choose", "text": "Reply", "notify": "Notice", "approval": ""],
        reminder: "Still waiting for you",
        highHint: "🔒 High risk: you can deny here; approving needs the iPhone app and Face ID",
        more: { "…and \($0) more" })

    /// "zh" for Chinese devices, "en" otherwise (the hub's own default is Chinese).
    static func language(for locale: [String] = Locale.preferredLanguages) -> String {
        (locale.first ?? "zh").lowercased().hasPrefix("zh") ? "zh" : "en"
    }

    /// Collapse whitespace, then clip to `n` UTF-16 units with an ellipsis, exactly like the hub's `one()`/`clip()`.
    static func one(_ s: String?, _ n: Int) -> String {
        let collapsed = (s ?? "").components(separatedBy: .whitespacesAndNewlines).filter { !$0.isEmpty }.joined(separator: " ")
        let units = Array(collapsed.utf16)
        guard units.count > n else { return collapsed }
        var cut = n - 1
        // never split a surrogate pair
        if cut > 0, UTF16.isLeadSurrogate(units[cut - 1]) { cut -= 1 }
        return String(decoding: units[..<cut], as: UTF16.self) + "…"
    }

    static func alert(for ask: Ask, language: String, reminder: Bool = false) -> Alert {
        let t = language == "en" ? en : zh
        let who = ask.origin?.keyName ?? "agent"
        let head: String
        if ask.type == "approval" {
            head = "\(icon[ask.risk] ?? "") \(who) · \(t.risk[ask.risk] ?? "")"
        } else {
            head = "\(icon[ask.risk] ?? "") \(who) · \(t.type[ask.type] ?? "")".trimmingCharacters(in: .whitespaces)
        }

        var body: String
        if ask.type == "approval" {
            let a = ask.action
            body = one(a?.command ?? a?.detail ?? a?.tool ?? "", 280)
            if let cwd = a?.cwd, !cwd.isEmpty { body += "\n📁 \(one(cwd, 80))" }
            if ask.risk == "high" { body += "\n\(t.highHint)" }
        } else if ask.type == "choice" {
            let labels = (ask.options ?? []).map(\.label)
            var parts: [String] = []
            if let b = ask.body, !b.isEmpty { parts.append(one(b, 160)) }
            var line = labels.prefix(4).joined(separator: " / ")
            if labels.count > 4 { line += " \(t.more(labels.count - 4))" }
            parts.append(line)
            body = parts.filter { !$0.isEmpty }.joined(separator: "\n")
        } else {
            body = one(ask.body ?? "", 280)
        }

        return Alert(
            title: "\(head)  #\(ask.bindingCode ?? "")",
            subtitle: reminder ? t.reminder : one(ask.title, 120),
            body: body)
    }
}
