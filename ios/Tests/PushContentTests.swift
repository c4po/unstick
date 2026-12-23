import XCTest
import UserNotifications
@testable import Unstick

/// What the notification extension does with a minimal-content push, with the hub stubbed.
final class PushContentTests: XCTestCase {
    override func setUp() { StubURLProtocol.reset() }

    private let cfg = (url: URL(string: "http://hub.test:8080")!, credential: "dvc_TEST")

    private func builder(configured: Bool = true, language: String = "zh") -> PushContentBuilder {
        PushContentBuilder(config: { configured ? self.cfg : nil }, session: StubURLProtocol.session, language: language)
    }

    /// The generic notification the hub sends in minimal mode.
    private func minimalPush(askId: String, category: String? = "APPROVAL", reminder: Bool = false, extra: [String: Any] = [:]) -> UNNotificationContent {
        let c = UNMutableNotificationContent()
        c.title = "Unstick"
        c.body = "有新的请求，点开查看"
        c.categoryIdentifier = PushCategory.open
        var hub: [String: Any] = ["v": 1, "id": askId, "type": "approval", "nonce": "n0nce", "risk": "low", "min": true]
        if let category { hub["category"] = category }
        if reminder { hub["reminder"] = true }
        for (k, v) in extra { hub[k] = v }
        c.userInfo = ["aps": ["mutable-content": 1], "hub": hub]
        return c
    }

    private func pendingFixture() throws -> Ask { try Fixture.decode(Ask.self, "ask-approval-pending") }

    func testFetchesTheAskAndBuildsTheRealNotification() async throws {
        let ask = try pendingFixture()
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-approval-pending")) }
        let (out, outcome) = await builder().build(minimalPush(askId: ask.id))
        XCTAssertEqual(outcome, .rendered)
        let expected = NotificationRenderer.alert(for: ask, language: "zh")
        XCTAssertEqual(out.title, expected.title)
        XCTAssertEqual(out.subtitle, expected.subtitle)
        XCTAssertEqual(out.body, expected.body)
        XCTAssertTrue(out.body.contains("npm test"))
        XCTAssertEqual(out.categoryIdentifier, PushCategory.approval, "the real buttons arrive only now")
        XCTAssertEqual(out.threadIdentifier, "default")
        XCTAssertEqual(out.userInfo["hub"] as? NSDictionary, minimalPush(askId: ask.id).userInfo["hub"] as? NSDictionary, "routing data is kept for the tap handler")
        // and it asked the hub the right way
        let req = try XCTUnwrap(StubURLProtocol.seen.first?.request)
        XCTAssertEqual(req.httpMethod, "GET")
        XCTAssertEqual(req.url?.path, "/v1/asks/\(ask.id)")
        XCTAssertEqual(req.value(forHTTPHeaderField: "authorization"), "Bearer dvc_TEST")
        XCTAssertEqual(StubURLProtocol.seen.count, 1)
    }

    func testAnAccountThatWantsToBeReadToGetsTheSiriHint() async throws {
        let ask = try pendingFixture()
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-approval-pending")) }
        let (plain, _) = await builder().build(minimalPush(askId: ask.id))
        XCTAssertFalse(plain.body.contains("Siri"))
        let (said, outcome) = await builder().build(minimalPush(askId: ask.id, extra: ["announce": true]))
        XCTAssertEqual(outcome, .rendered)
        XCTAssertTrue(said.body.hasSuffix("「拒绝 Unstick」。"), said.body)
        let p = try XCTUnwrap(HubPush(userInfo: minimalPush(askId: ask.id, extra: ["announce": true]).userInfo))
        XCTAssertTrue(p.announce)
    }

    func testReminderAndEnglish() async throws {
        let ask = try pendingFixture()
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-approval-pending")) }
        let (out, _) = await builder(language: "en").build(minimalPush(askId: ask.id, reminder: true))
        XCTAssertTrue(out.title.hasPrefix("Still waiting for you: "), out.title)
        XCTAssertTrue(out.subtitle.contains("Low risk"), out.subtitle)
    }

    func testHubUnreachableLeavesTheGenericOpenOnlyNotification() async throws {
        let ask = try pendingFixture()
        for failure in [{ throw URLError(.notConnectedToInternet) }, { throw URLError(.timedOut) }] as [() throws -> (Int, Data)] {
            StubURLProtocol.handler = { _ in try failure() }
            let (out, outcome) = await builder().build(minimalPush(askId: ask.id))
            guard case .fetchFailed = outcome else { return XCTFail("expected fetchFailed, got \(outcome)") }
            XCTAssertEqual(out.title, "Unstick")
            XCTAssertEqual(out.categoryIdentifier, PushCategory.open, "no Approve button on text the human cannot see")
        }
    }

    func testHubErrorsLeaveItGeneric() async throws {
        let ask = try pendingFixture()
        for status in [401, 404, 500] {
            StubURLProtocol.handler = { _ in (status, json(["error": ["code": "x", "message": "no"]])) }
            let (out, outcome) = await builder().build(minimalPush(askId: ask.id))
            guard case .fetchFailed = outcome else { return XCTFail("status \(status): expected fetchFailed, got \(outcome)") }
            XCTAssertEqual(out.categoryIdentifier, PushCategory.open)
        }
    }

    func testNoCredentialsMeansGenericAndNoNetwork() async throws {
        let (out, outcome) = await builder(configured: false).build(minimalPush(askId: try pendingFixture().id))
        XCTAssertEqual(outcome, .noCredentials)
        XCTAssertEqual(out.categoryIdentifier, PushCategory.open)
        XCTAssertTrue(StubURLProtocol.seen.isEmpty)
    }

    func testOnlyMinimalPushesAreTouched() async throws {
        let ask = try pendingFixture()
        // a full-content push (no `min`)
        let full = UNMutableNotificationContent()
        full.title = "Bash: npm test"
        full.categoryIdentifier = PushCategory.approval
        full.userInfo = ["hub": ["v": 1, "id": ask.id, "type": "approval", "risk": "low"]]
        var (out, outcome) = await builder().build(full)
        XCTAssertEqual(outcome, .notMinimal)
        XCTAssertEqual(out.title, full.title)
        // the quiet "handled elsewhere" replacement
        (out, outcome) = await builder().build(minimalPush(askId: ask.id, extra: ["resolved": true]))
        XCTAssertEqual(outcome, .notMinimal)
        // something that is not ours at all
        let foreign = UNMutableNotificationContent()
        foreign.userInfo = ["other": 1]
        (_, outcome) = await builder().build(foreign)
        XCTAssertEqual(outcome, .notMinimal)
        XCTAssertTrue(StubURLProtocol.seen.isEmpty, "none of these may cost a request")
    }

    func testAnAskThatIsAlreadySettledStaysGeneric() async throws {
        let settled = try Fixture.decode(Ask.self, "ask-approval-declined")
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-approval-declined")) }
        let (out, outcome) = await builder().build(minimalPush(askId: settled.id))
        XCTAssertEqual(outcome, .notPending)
        XCTAssertEqual(out.categoryIdentifier, PushCategory.open, "never offer Approve on an ask that is already decided")
        XCTAssertEqual(out.title, "Unstick")
    }

    func testAnswerForADifferentAskIsRejected() async throws {
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-approval-pending")) }   // not the id the push names
        let (out, outcome) = await builder().build(minimalPush(askId: "ask_ZZZZZZZZZZZZZZZZZZZZZZZZZZ"))
        XCTAssertEqual(outcome, .mismatch)
        XCTAssertEqual(out.categoryIdentifier, PushCategory.open)
    }

    func testAnUnknownCategoryIsNeverApplied() async throws {
        let ask = try pendingFixture()
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-approval-pending")) }
        let (out, outcome) = await builder().build(minimalPush(askId: ask.id, category: "SOMETHING_ELSE"))
        XCTAssertEqual(outcome, .rendered)
        XCTAssertEqual(out.categoryIdentifier, PushCategory.open)
        XCTAssertTrue(out.body.contains("npm test"), "the text is still shown")
        let (none, _) = await builder().build(minimalPush(askId: ask.id, category: nil))
        XCTAssertEqual(none.categoryIdentifier, PushCategory.open)
    }

    func testHighRiskSaysWhereToApprove() async throws {
        var ask = try pendingFixture()
        ask.risk = "high"
        let data = try JSONEncoder().encode(ask)   // the encoder keeps Swift names, so re-key it for the stub
        let obj = try XCTUnwrap(try JSONSerialization.jsonObject(with: data) as? [String: Any])
        let snake = try Fixture.data("ask-approval-pending")
        var raw = try XCTUnwrap(try JSONSerialization.jsonObject(with: snake) as? [String: Any])
        raw["risk"] = obj["risk"]
        StubURLProtocol.handler = { _ in (200, json(raw)) }
        let (out, _) = await builder().build(minimalPush(askId: ask.id, category: "APPROVAL_HIGH", extra: ["risk": "high"]))
        XCTAssertTrue(out.body.contains("Face ID"))
        XCTAssertEqual(out.categoryIdentifier, PushCategory.approvalHigh)
    }

    // MARK: choice buttons

    private func choicePush(_ ask: Ask) -> UNNotificationContent { minimalPush(askId: ask.id, category: PushCategory.open, extra: ["type": "choice"]) }

    private static func encode(_ ask: Ask) throws -> Data {
        let e = JSONEncoder()
        e.keyEncodingStrategy = .convertToSnakeCase
        return try e.encode(ask)
    }

    private func choiceAsk(options: [(String, String)], multi: Bool = false, risk: String = "low") throws -> Ask {
        var ask = try Fixture.decode(Ask.self, "ask-choice-pending")
        ask.options = options.map { AskOption(id: $0.0, label: $0.1) }
        ask.spec = AskSpec(multi: multi)
        ask.risk = risk
        return ask
    }

    func testAShortLowRiskChoiceBecomesRealButtons() async throws {
        let ask = try choiceAsk(options: [("staging", "Staging"), ("prod", "Production")])
        let data = try Self.encode(ask)
        StubURLProtocol.handler = { _ in (200, data) }
        var registered: [UNNotificationCategory] = []
        let b = PushContentBuilder(config: { self.cfg }, session: StubURLProtocol.session, language: "zh", registerCategory: { registered.append($0) })
        let (out, outcome) = await b.build(choicePush(ask))
        XCTAssertEqual(outcome, .rendered)
        let cat = try XCTUnwrap(registered.first)
        XCTAssertEqual(registered.count, 1)
        XCTAssertTrue(cat.identifier.hasPrefix(PushCategory.dynamicPrefix))
        XCTAssertEqual(out.categoryIdentifier, cat.identifier)
        XCTAssertEqual(cat.actions.map(\.identifier), ["opt:staging", "opt:prod"])
        XCTAssertEqual(cat.actions.map(\.title), ["Staging", "Production"])
    }

    func testTheCategoryIdentifierIsStableAndDependsOnTheOptions() throws {
        let a = try XCTUnwrap(PushContentBuilder.choiceCategory(for: choiceAsk(options: [("a", "A"), ("b", "B")])))
        let again = try XCTUnwrap(PushContentBuilder.choiceCategory(for: choiceAsk(options: [("a", "A"), ("b", "B")])))
        let other = try XCTUnwrap(PushContentBuilder.choiceCategory(for: choiceAsk(options: [("a", "A"), ("c", "B")])))
        let relabelled = try XCTUnwrap(PushContentBuilder.choiceCategory(for: choiceAsk(options: [("a", "A"), ("b", "Bee")])))
        XCTAssertEqual(a.identifier, again.identifier, "the same question must not pile up categories")
        XCTAssertNotEqual(a.identifier, other.identifier)
        XCTAssertNotEqual(a.identifier, relabelled.identifier, "buttons show labels, so a new label is a new category")
        XCTAssertEqual(a.identifier.count, PushCategory.dynamicPrefix.count + 16)
    }

    func testChoicesThatDoNotFitStayOpenOnly() throws {
        XCTAssertNil(PushContentBuilder.choiceCategory(for: try choiceAsk(options: [("a", "A")])), "one option is not a choice")
        XCTAssertNil(PushContentBuilder.choiceCategory(for: try choiceAsk(options: [("a", "A"), ("b", "B"), ("c", "C"), ("d", "D")])), "the Watch shows two buttons without scrolling")
        XCTAssertNil(PushContentBuilder.choiceCategory(for: try choiceAsk(options: [("a", "A"), ("b", "B")], multi: true)), "multi-select needs the app")
        XCTAssertNil(PushContentBuilder.choiceCategory(for: try choiceAsk(options: [("a", "A"), ("b", "B")], risk: "medium")))
        XCTAssertNil(PushContentBuilder.choiceCategory(for: try choiceAsk(options: [("a", "A"), ("b", "B")], risk: "high")))
        var approval = try pendingFixture(); approval.risk = "low"
        XCTAssertNil(PushContentBuilder.choiceCategory(for: approval), "approvals keep Approve / Deny")
    }

    func testLongLabelsAreClippedForTheButton() throws {
        let cat = try XCTUnwrap(PushContentBuilder.choiceCategory(for: choiceAsk(options: [("a", "部署到生产环境并且通知团队里所有的人"), ("b", "No")])))
        XCTAssertLessThanOrEqual(cat.actions[0].title.count, PushContentBuilder.maxButtonTitle)
        XCTAssertTrue(cat.actions[0].title.hasSuffix("…"))
        XCTAssertEqual(cat.actions[1].title, "No")
    }

    func testDangerOptionsAreDestructiveButtons() throws {
        var ask = try choiceAsk(options: [("go", "Go"), ("stop", "Stop")])
        ask.options?[1].style = "danger"
        let cat = try XCTUnwrap(PushContentBuilder.choiceCategory(for: ask))
        XCTAssertFalse(cat.actions[0].options.contains(.destructive))
        XCTAssertTrue(cat.actions[1].options.contains(.destructive))
    }

    func testAFailedFetchNeverRegistersButtons() async throws {
        let ask = try choiceAsk(options: [("a", "A"), ("b", "B")])
        StubURLProtocol.handler = { _ in (500, Data()) }
        var registered: [UNNotificationCategory] = []
        let b = PushContentBuilder(config: { self.cfg }, session: StubURLProtocol.session, language: "zh", registerCategory: { registered.append($0) })
        let (out, outcome) = await b.build(choicePush(ask))
        guard case .fetchFailed = outcome else { return XCTFail("expected fetchFailed, got \(outcome)") }
        XCTAssertTrue(registered.isEmpty)
        XCTAssertEqual(out.categoryIdentifier, PushCategory.open, "never a button on content that was not seen")
    }

    func testSharedConfigRoundTrip() {
        let savedURL = Keychain.get(SharedConfig.urlAccount)
        let savedCred = Keychain.get(SharedConfig.credentialAccount)
        defer {
            if let savedURL { _ = Keychain.set(savedURL, for: SharedConfig.urlAccount) } else { SharedConfig.clear() }
            if let savedCred { _ = Keychain.set(savedCred, for: SharedConfig.credentialAccount) } else { Keychain.delete(SharedConfig.credentialAccount) }
        }
        SharedConfig.save(url: URL(string: "http://hub.test:8080")!)
        XCTAssertTrue(Keychain.set("dvc_ROUNDTRIP", for: SharedConfig.credentialAccount))
        XCTAssertEqual(SharedConfig.load()?.url.absoluteString, "http://hub.test:8080")
        XCTAssertEqual(SharedConfig.load()?.credential, "dvc_ROUNDTRIP")
        SharedConfig.clear()
        XCTAssertNil(SharedConfig.load())
    }

    func testPushParsesTheMinimalFields() throws {
        let c = minimalPush(askId: "ask_ABCDEFGHJKMNPQRSTVWXYZ0123", category: "APPROVAL_UNLOCK", reminder: true)
        let p = try XCTUnwrap(HubPush(userInfo: c.userInfo))
        XCTAssertTrue(p.minimal)
        XCTAssertTrue(p.reminder)
        XCTAssertEqual(p.intendedCategory, "APPROVAL_UNLOCK")
        XCTAssertFalse(p.resolved)
    }
}
