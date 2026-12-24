import Foundation

/// The text of a request notification, built from the ask the extension fetched from the hub.
///
/// This mirrors the hub's renderer (hub/internal/render) and its `alertFor` (hub/internal/notify/apns), and says exactly the same
/// thing: the hub's `HUB_PUSH_CONTENT=full` mode puts these strings in the push, the minimal mode lets the phone build them. The
/// golden file ios/Tests/Fixtures/render-golden.json is checked in ios/Tests/RendererTests.swift and by the hub's own tests.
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
        var colon: String
        var inDir: (String) -> String
        var more: (Int) -> String
    }

    private static let zh = Strings(
        risk: ["low": "低风险", "medium": "中风险", "high": "高风险"],
        type: ["choice": "请选择", "text": "请输入", "notify": "通知", "approval": ""],
        reminder: "仍在等待你的决定",
        highHint: "批准要在 iPhone 上用 Face ID；这里可直接拒绝",
        colon: "：",
        inDir: { "在 \($0) 目录" },
        more: { "…还有 \($0) 项" })

    private static let en = Strings(
        risk: ["low": "Low risk", "medium": "Medium risk", "high": "High risk"],
        type: ["choice": "Choose", "text": "Reply", "notify": "Notice", "approval": ""],
        reminder: "Still waiting for you",
        highHint: "Approve on the iPhone with Face ID; you can deny here",
        colon: ": ",
        inDir: { "in \($0)" },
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

    /// Written to be HEARD first (Siri reads it out on AirPods) and seen second; see `renderAlert` in hub/internal/render.
    static func alert(for ask: Ask, language: String, reminder: Bool = false) -> Alert {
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
        return Alert(title: title, subtitle: "\(who) · \(kind)  #\(ask.bindingCode ?? "")", body: lines.filter { !$0.isEmpty }.joined(separator: "\n"))
    }
}
