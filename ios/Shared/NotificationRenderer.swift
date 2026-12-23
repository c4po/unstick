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

    private struct Hints {
        var approvalLow: String
        var approvalMedium: String
        var approvalHigh: String
        var text: String
        var choice: String
    }

    private struct Strings {
        var risk: [String: String]
        var type: [String: String]
        var reminder: String
        var highHint: String
        var colon: String
        var inDir: (String) -> String
        var hint: Hints
        var more: (Int) -> String
    }

    private static let zh = Strings(
        risk: ["low": "低风险", "medium": "中风险", "high": "高风险"],
        type: ["choice": "请选择", "text": "请输入", "notify": "通知", "approval": ""],
        reminder: "仍在等待你的决定",
        highHint: "批准要在 iPhone 上用 Face ID；这里可直接拒绝",
        colon: "：",
        inDir: { "在 \($0) 目录" },
        hint: Hints(
            approvalLow: "要回复吗？对 Siri 说「批准 Unstick」或「拒绝 Unstick」。",
            approvalMedium: "要回复吗？对 Siri 说「拒绝 Unstick」；批准要在手机上。",
            approvalHigh: "要拒绝吗？对 Siri 说「拒绝 Unstick」。",
            text: "要回复吗？对 Siri 说「回答 Unstick」。",
            choice: "要回复吗？对 Siri 说「选择 Unstick」。"),
        more: { "…还有 \($0) 项" })

    private static let en = Strings(
        risk: ["low": "Low risk", "medium": "Medium risk", "high": "High risk"],
        type: ["choice": "Choose", "text": "Reply", "notify": "Notice", "approval": ""],
        reminder: "Still waiting for you",
        highHint: "Approve on the iPhone with Face ID; you can deny here",
        colon: ": ",
        inDir: { "in \($0)" },
        hint: Hints(
            approvalLow: "Reply? Tell Siri \"Approve Unstick\" or \"Deny Unstick\".",
            approvalMedium: "Reply? Tell Siri \"Deny Unstick\"; approving needs the phone.",
            approvalHigh: "Deny? Tell Siri \"Deny Unstick\".",
            text: "Reply? Tell Siri \"Answer Unstick\".",
            choice: "Reply? Tell Siri \"Choose Unstick\"."),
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

    /// The last folder of a path, like the hub's `lastDir`.
    private static func lastDir(_ path: String?) -> String {
        (path ?? "").split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? ""
    }

    private static func spokenHint(_ ask: Ask, _ t: Strings) -> String {
        switch ask.type {
        case "approval": return ask.risk == "low" ? t.hint.approvalLow : ask.risk == "high" ? t.hint.approvalHigh : t.hint.approvalMedium
        case "text": return ask.risk == "high" ? "" : t.hint.text
        case "choice": return ask.risk == "low" && ask.spec?.multi != true && (ask.options?.count ?? 0) >= 2 ? t.hint.choice : ""
        default: return ""
        }
    }

    /// Written to be HEARD first (Siri reads it out on AirPods) and seen second; see `renderAlert` in server/src/render.mjs.
    static func alert(for ask: Ask, language: String, reminder: Bool = false, announce: Bool = false) -> Alert {
        let t = language == "en" ? en : zh
        let who = ask.origin?.keyName ?? "agent"
        let shownTitle = one(ask.title, 60)
        var title = shownTitle
        if ask.type == "approval", ask.risk != "low" { title = "\(t.risk[ask.risk] ?? "")\(t.colon)\(title)" }
        if reminder { title = "\(t.reminder)\(t.colon)\(title)" }
        let kind = ask.type == "approval" ? (t.risk[ask.risk] ?? "") : (t.type[ask.type] ?? "")

        var lines: [String] = []
        if ask.type == "approval" {
            let a = ask.action
            let raw = a?.command ?? a?.detail ?? a?.tool ?? ""
            let what = one(raw, 140)
            if !what.isEmpty, shownTitle.range(of: one(raw, 100_000)) == nil { lines.append(what) }
            let dir = lastDir(a?.cwd)
            if !dir.isEmpty { lines.append(t.inDir(one(dir, 40))) }
            if ask.risk == "high" { lines.append(t.highHint) }
        } else if ask.type == "choice" {
            let labels = (ask.options ?? []).map(\.label)
            if let b = ask.body, !b.isEmpty { lines.append(one(b, 120)) }
            var line = labels.prefix(4).joined(separator: " / ")
            if labels.count > 4 { line += " \(t.more(labels.count - 4))" }
            lines.append(line)
        } else if let b = ask.body, !b.isEmpty {
            lines.append(one(b, 160))
        }
        if announce {
            let hint = spokenHint(ask, t)
            if !hint.isEmpty { lines.append(hint) }
        }
        return Alert(title: title, subtitle: "\(who) · \(kind)  #\(ask.bindingCode ?? "")", body: lines.filter { !$0.isEmpty }.joined(separator: "\n"))
    }
}
