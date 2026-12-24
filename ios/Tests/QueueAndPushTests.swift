import UserNotifications
import XCTest
@testable import Unstick

/// Delivers answers according to a script.
final class ScriptedSender: AnswerSending, @unchecked Sendable {
    var script: [Result<Void, Error>]
    var sent: [QueuedAnswer] = []
    init(_ script: [Result<Void, Error>]) { self.script = script }

    func answer(_ a: QueuedAnswer) async throws -> Ask {
        sent.append(a)
        let next = script.isEmpty ? .success(()) : script.removeFirst()
        try next.get()
        return try Fixture.decode(Ask.self, "ask-approval-declined")
    }
}

final class AnswerQueueTests: XCTestCase {
    private func tempURL() -> URL {
        FileManager.default.temporaryDirectory.appendingPathComponent("queue-\(UUID().uuidString).json")
    }

    func testAnswerSurvivesARestartBeforeItIsSent() async {
        let url = tempURL()
        let q1 = AnswerQueue(fileURL: url)
        await q1.enqueue(askId: "ask_A", nonce: "n", action: "accept", optionId: "allow", via: "notification")
        let q2 = AnswerQueue(fileURL: url)   // "the app was killed and relaunched"
        let count = await q2.count
        XCTAssertEqual(count, 1)
        let pending = await q2.pending
        XCTAssertEqual(pending.first?.askId, "ask_A")
    }

    func testTappingTwiceQueuesOnce() async {
        let q = AnswerQueue(fileURL: tempURL())
        let a = await q.enqueue(askId: "ask_A", nonce: "n", action: "accept", optionId: "allow", via: "app")
        let b = await q.enqueue(askId: "ask_A", nonce: "n", action: "decline", optionId: "deny", via: "app")
        XCTAssertEqual(a.idempotencyKey, b.idempotencyKey)
        let count = await q.count
        XCTAssertEqual(count, 1)
    }

    func testDeliveredAnswerLeavesTheQueue() async {
        let q = AnswerQueue(fileURL: tempURL())
        await q.enqueue(askId: "ask_A", nonce: "n", action: "accept", optionId: "allow", via: "app")
        let r = await q.flush(using: ScriptedSender([.success(())]))
        XCTAssertEqual(r, [.delivered(askId: "ask_A")])
        let count = await q.count
        XCTAssertEqual(count, 0)
    }

    func testNetworkTroubleKeepsTheAnswerForLater() async {
        let q = AnswerQueue(fileURL: tempURL())
        await q.enqueue(askId: "ask_A", nonce: "n", action: "accept", optionId: "allow", via: "notification")
        let sender = ScriptedSender([.failure(URLError(.notConnectedToInternet)), .failure(HubError(status: 503, code: "http_503", message: "x")), .success(())])
        var r = await q.flush(using: sender)
        XCTAssertEqual(r, [])
        r = await q.flush(using: sender)
        XCTAssertEqual(r, [])
        let kept = await q.pending
        XCTAssertEqual(kept.first?.attempts, 2)
        r = await q.flush(using: sender)
        XCTAssertEqual(r, [.delivered(askId: "ask_A")])
        XCTAssertEqual(sender.sent.map(\.idempotencyKey).count, 3)
        XCTAssertEqual(Set(sender.sent.map(\.idempotencyKey)).count, 1, "every retry carries the same idempotency key")
    }

    func testSettledAndRejectedAnswersAreDroppedNotRetried() async {
        let q = AnswerQueue(fileURL: tempURL())
        await q.enqueue(askId: "ask_A", nonce: "n", action: "accept", optionId: "allow", via: "app")
        await q.enqueue(askId: "ask_B", nonce: "n", action: "accept", optionId: "allow", via: "app")
        await q.enqueue(askId: "ask_C", nonce: "n", action: "accept", optionId: "allow", via: "app")
        let sender = ScriptedSender([
            .failure(HubError(status: 409, code: "already_expired", message: "expired")),
            .failure(HubError(status: 403, code: "bad_nonce", message: "nonce")),
            .failure(HubError(status: 429, code: "rate_limited", message: "slow down")),
        ])
        let r = await q.flush(using: sender)
        XCTAssertEqual(r, [.settled(askId: "ask_A", code: "already_expired"), .rejected(askId: "ask_B", code: "bad_nonce")])
        let left = await q.pending
        XCTAssertEqual(left.map(\.askId), ["ask_C"], "a rate limit is temporary, so that one stays")
    }

    func testAnOldAnswerIsAbandoned() async {
        var clock = Date()
        let q = AnswerQueue(fileURL: tempURL(), now: { clock })
        await q.enqueue(askId: "ask_A", nonce: "n", action: "accept", optionId: "allow", via: "app")
        clock = clock.addingTimeInterval(AnswerQueue.maxAge + 1)
        let sender = ScriptedSender([])
        let r = await q.flush(using: sender)
        XCTAssertEqual(r, [.settled(askId: "ask_A", code: "abandoned")])
        XCTAssertTrue(sender.sent.isEmpty, "a stale answer is never sent")
    }
}

final class PushTests: XCTestCase {
    /// Exactly the shape the hub's APNs channel builds (hub/internal/notify/apns).
    private let userInfo: [AnyHashable: Any] = [
        "aps": ["alert": ["title": "t", "body": "b"], "category": "APPROVAL"],
        "hub": ["v": 1, "id": "ask_A9XVNYDFWS6F251G8Z0PR9T4SR", "type": "approval", "nonce": "abc123", "risk": "low", "code": "D6", "expires_at": "2027-01-15T08:05:00.000Z"],
    ]

    func testParsesTheHubPayload() throws {
        let p = try XCTUnwrap(HubPush(userInfo: userInfo))
        XCTAssertEqual(p.askId, "ask_A9XVNYDFWS6F251G8Z0PR9T4SR")
        XCTAssertEqual(p.nonce, "abc123")
        XCTAssertEqual(p.type, "approval")
        XCTAssertFalse(p.resolved)
    }

    func testResolvedReplacementCarriesNoNonce() throws {
        let p = try XCTUnwrap(HubPush(userInfo: ["aps": [:], "hub": ["v": 1, "id": "ask_A9XVNYDFWS6F251G8Z0PR9T4SR", "status": "answered", "resolved": true]]))
        XCTAssertTrue(p.resolved)
        XCTAssertNil(p.nonce)
    }

    func testIgnoresPushesThatAreNotOurs() {
        XCTAssertNil(HubPush(userInfo: ["aps": [:]]))
        XCTAssertNil(HubPush(userInfo: ["hub": ["id": "not-an-ask"]]))
        XCTAssertNil(HubPush(userInfo: ["hub": "nope"]))
    }

    func testButtonsMapToAnswers() {
        XCTAssertEqual(PushAction.answer(forButton: "allow")?.action, "accept")
        XCTAssertEqual(PushAction.answer(forButton: "allow")?.optionId, "allow")
        XCTAssertEqual(PushAction.answer(forButton: "deny")?.action, "decline")
        XCTAssertNil(PushAction.answer(forButton: UNNotificationDefaultActionIdentifier))
        XCTAssertNil(PushAction.answer(forButton: UNNotificationDismissActionIdentifier))
        XCTAssertNil(PushAction.answer(forButton: "something-else"))
    }

    func testCategoriesMatchTheHubAndTheRiskLevels() throws {
        let cats = Dictionary(uniqueKeysWithValues: NotificationCoordinator.categories().map { ($0.identifier, $0) })
        XCTAssertEqual(Set(cats.keys), Set(PushCategory.all))
        XCTAssertEqual(PushCategory.text, "ASK_TEXT")
        let text = try XCTUnwrap(cats[PushCategory.text])
        XCTAssertEqual(text.actions.map(\.identifier), [PushAction.reply])
        let reply = try XCTUnwrap(text.actions.first as? UNTextInputNotificationAction, "free text must open the system text input (Watch: dictation)")
        XCTAssertEqual(reply.textInputButtonTitle, "发送")
        XCTAssertFalse(reply.options.contains(.authenticationRequired), "a text answer is low risk by construction; high risk never gets this category")
        XCTAssertEqual(PushCategory.approval, "APPROVAL")
        XCTAssertEqual(PushCategory.approvalUnlock, "APPROVAL_UNLOCK")
        XCTAssertEqual(PushCategory.approvalHigh, "APPROVAL_HIGH")

        let low = try XCTUnwrap(cats[PushCategory.approval])
        XCTAssertEqual(low.actions.map(\.identifier), ["allow", "deny"])
        XCTAssertTrue(low.actions.allSatisfy { !$0.options.contains(.authenticationRequired) }, "low risk: one tap on the lock screen")

        let mid = try XCTUnwrap(cats[PushCategory.approvalUnlock])
        let allow = try XCTUnwrap(mid.actions.first { $0.identifier == "allow" })
        let deny = try XCTUnwrap(mid.actions.first { $0.identifier == "deny" })
        XCTAssertTrue(allow.options.contains(.authenticationRequired), "medium risk: approving needs the phone unlocked")
        XCTAssertFalse(deny.options.contains(.authenticationRequired), "denying is always free")

        let high = try XCTUnwrap(cats[PushCategory.approvalHigh])
        XCTAssertEqual(high.actions.map(\.identifier), ["deny"], "high risk: it can only be denied from the notification, approving needs the app")
        XCTAssertFalse(high.actions.contains { $0.identifier == "allow" })
    }
}

final class KeychainTests: XCTestCase {
    func testRoundTrip() {
        let account = "test-\(UUID().uuidString)"
        XCTAssertNil(Keychain.get(account))
        XCTAssertTrue(Keychain.set("dvc_secret", for: account))
        XCTAssertEqual(Keychain.get(account), "dvc_secret")
        XCTAssertTrue(Keychain.set("dvc_other", for: account), "overwriting works")
        XCTAssertEqual(Keychain.get(account), "dvc_other")
        XCTAssertTrue(Keychain.delete(account))
        XCTAssertNil(Keychain.get(account))
    }
}
