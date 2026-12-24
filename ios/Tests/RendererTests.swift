import XCTest
@testable import Unstick

/// The notification text the phone builds must be word for word what the hub would have put in a full-content push.
/// The golden file (Fixtures/render-golden.json) was made once by the hub's own code. It is the shared spec: the hub's renderer
/// (hub/internal/render) is tested against the same file.
final class RendererTests: XCTestCase {
    private struct Case {
        var name: String
        var lang: String
        var reminder: Bool
        var ask: Ask
        var expected: NotificationRenderer.Alert
    }

    private func cases() throws -> [Case] {
        let raw = try XCTUnwrap(try JSONSerialization.jsonObject(with: Fixture.data("render-golden")) as? [[String: Any]])
        return try raw.map { c in
            let ask = try HubClient.decoder.decode(Ask.self, from: JSONSerialization.data(withJSONObject: try XCTUnwrap(c["ask"])))
            let e = try XCTUnwrap(c["expected"] as? [String: String])
            return Case(name: c["name"] as? String ?? "?", lang: c["lang"] as? String ?? "zh", reminder: c["reminder"] as? Bool ?? false, ask: ask,
                        expected: .init(title: e["title"] ?? "", subtitle: e["subtitle"] ?? "", body: e["body"] ?? ""))
        }
    }

    func testEveryGoldenCaseMatchesTheHub() throws {
        let all = try cases()
        XCTAssertGreaterThan(all.count, 20, "the golden file looks empty")
        for c in all {
            let got = NotificationRenderer.alert(for: c.ask, language: c.lang, reminder: c.reminder)
            XCTAssertEqual(got.title, c.expected.title, "title: \(c.name)")
            XCTAssertEqual(got.subtitle, c.expected.subtitle, "subtitle: \(c.name)")
            XCTAssertEqual(got.body, c.expected.body, "body: \(c.name)")
        }
    }

    // What it sounds like through AirPods: the question first, no emoji, no full path, and a closing line only when asked for.
    private func spoken(_ a: NotificationRenderer.Alert) -> String { [a.title, a.subtitle, a.body].joined(separator: "\n") }

    func testTheQuestionComesFirstAndNothingIsReadTwice() throws {
        var ask = try Fixture.decode(Ask.self, "ask-approval-pending")
        ask.title = "Bash: npm test"
        ask.action = AskAction(kind: "bash", tool: nil, command: "npm test", cwd: "/home/dev/workspaces/project/ios", detail: nil)
        let a = NotificationRenderer.alert(for: ask, language: "zh")
        XCTAssertEqual(a.title, "Bash: npm test", "the first thing read is what is being asked")
        XCTAssertTrue(a.subtitle.hasPrefix("default · 低风险"))
        XCTAssertEqual(a.body, "在 ios 目录", "the command is already in the title; the path is only its last folder")
        for emoji in ["🟢", "🟡", "🔴", "📁", "🔒"] { XCTAssertFalse(spoken(a).contains(emoji), "Siri would say the emoji's name") }
        XCTAssertFalse(spoken(a).contains("/home"))
    }

    func testRiskIsTheFirstWordWhenItIsNotLow() throws {
        var ask = try Fixture.decode(Ask.self, "ask-approval-pending")
        ask.risk = "medium"
        XCTAssertTrue(NotificationRenderer.alert(for: ask, language: "zh").title.hasPrefix("中风险："))
        ask.risk = "high"
        XCTAssertTrue(NotificationRenderer.alert(for: ask, language: "en").title.hasPrefix("High risk: "))
    }

    func testNothingTellsTheListenerWhatToSayToSiri() throws {
        for name in ["ask-approval-pending", "ask-choice-pending", "ask-text-pending"] {
            let ask = try Fixture.decode(Ask.self, name)
            for lang in ["zh", "en"] { XCTAssertFalse(spoken(NotificationRenderer.alert(for: ask, language: lang)).contains("Siri"), "\(name) \(lang)") }
        }
    }

    func testClippingNeverSplitsAnEmoji() {
        // 118 letters + one emoji (2 UTF-16 units) + more: the cut at 119 units would land inside the pair
        let s = String(repeating: "a", count: 118) + "😀" + "tail"
        let out = NotificationRenderer.one(s, 120)
        XCTAssertTrue(out.hasSuffix("…"))
        XCTAssertFalse(out.contains("\u{FFFD}"))
        XCTAssertEqual(out, String(repeating: "a", count: 118) + "…")
    }

    func testLanguageFollowsTheDevice() {
        XCTAssertEqual(NotificationRenderer.language(for: ["zh-Hans-CN", "en-US"]), "zh")
        XCTAssertEqual(NotificationRenderer.language(for: ["zh-Hant-TW"]), "zh")
        XCTAssertEqual(NotificationRenderer.language(for: ["en-US", "zh-Hans"]), "en")
        XCTAssertEqual(NotificationRenderer.language(for: ["de-DE"]), "en")
        XCTAssertEqual(NotificationRenderer.language(for: []), "zh")
    }
}
