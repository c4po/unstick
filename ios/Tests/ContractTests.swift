import XCTest
@testable import Unstick

/// Runs the app's real client + queue against a real hub process. Skipped unless started by ios/scripts/contract-test.mjs,
/// which boots the hub, creates the account and the asks, and checks the hub's side afterwards.
final class ContractTests: XCTestCase {
    private func env(_ key: String) throws -> String {
        guard let v = ProcessInfo.processInfo.environment[key], !v.isEmpty else { throw XCTSkip("run via ios/scripts/contract-test.mjs") }
        return v
    }

    func testAppClientAgainstTheRealHub() async throws {
        let baseString = try env("UNSTICK_CONTRACT_URL")   // read first: a skip thrown inside XCTUnwrap would be reported as a failure
        let base = try XCTUnwrap(URL(string: baseString))
        let client = HubClient(baseURL: base, credential: try env("UNSTICK_CONTRACT_CRED"))

        // reachability and identity
        try await HubClient(baseURL: base, credential: nil).health()
        let me = try await client.me()
        XCTAssertEqual(me.hubId, try env("UNSTICK_CONTRACT_HUB_ID"))

        // the push token is accepted
        try await client.setApnsToken(String(repeating: "ab", count: 32), env: "sandbox", name: "contract phone")

        // the pending list contains what the agent asked, with the nonce needed to answer
        let ids = ["ALLOW", "DENY", "CHOICE", "TEXT"].map { (k: String) -> String in (try? env("UNSTICK_CONTRACT_ASK_\(k)")) ?? "" }
        let pending = try await client.pending()
        for id in ids { XCTAssertTrue(pending.contains { $0.id == id }, "pending list lacks \(id)") }
        func ask(_ id: String) throws -> Ask { try XCTUnwrap(pending.first { $0.id == id }) }
        for id in ids { XCTAssertNotNil(try ask(id).nonce, "device view carries the nonce") }
        XCTAssertEqual(try ask(ids[2]).options?.map(\.id), ["staging", "prod"])
        XCTAssertEqual(try ask(ids[3]).spec?.text?.maxLen, 80)

        // seen receipt
        try await client.receipt(ids[0], kind: "seen")

        // answer all four through the persistent queue, exactly like a notification tap would
        let queueFile = FileManager.default.temporaryDirectory.appendingPathComponent("contract-\(UUID().uuidString).json")
        let queue = AnswerQueue(fileURL: queueFile)
        await queue.enqueue(askId: ids[0], nonce: try XCTUnwrap(ask(ids[0]).nonce), action: "accept", optionId: "allow", via: "notification")
        await queue.enqueue(askId: ids[1], nonce: try XCTUnwrap(ask(ids[1]).nonce), action: "decline", optionId: "deny", via: "notification")
        await queue.enqueue(askId: ids[2], nonce: try XCTUnwrap(ask(ids[2]).nonce), action: "accept", optionId: "prod", via: "app")
        await queue.enqueue(askId: ids[3], nonce: try XCTUnwrap(ask(ids[3]).nonce), action: "accept", optionId: nil, text: "fix the flaky test", via: "app")
        let results = await queue.flush(using: client)
        XCTAssertEqual(results, ids.map { .delivered(askId: $0) })
        let left = await queue.count
        XCTAssertEqual(left, 0)

        // a second tap on an ask that is already settled is recognised, not retried
        await queue.enqueue(askId: ids[0], nonce: try XCTUnwrap(ask(ids[0]).nonce), action: "decline", optionId: "deny", via: "notification")
        let again = await queue.flush(using: client)
        XCTAssertEqual(again, [.settled(askId: ids[0], code: "already_answered")])

        // a wrong nonce is rejected for good
        let stale = try await client.ask(try env("UNSTICK_CONTRACT_ASK_NONCE"))
        await queue.enqueue(askId: stale.id, nonce: "wrong-nonce", action: "accept", optionId: "allow", via: "notification")
        let bad = await queue.flush(using: client)
        XCTAssertEqual(bad, [.rejected(askId: stale.id, code: "bad_nonce")])

        // nothing is pending for us any more except the one we deliberately mis-answered
        let after = try await client.pending()
        XCTAssertEqual(after.map(\.id), [stale.id])

        // sign-up from the app: new account, credential works
        let reg = try await HubClient(baseURL: base, credential: nil).register(deviceName: "contract signup", apnsToken: String(repeating: "cd", count: 32), apnsEnv: "sandbox", registerToken: nil)
        let me2 = try await HubClient(baseURL: base, credential: reg.device.credential).me()
        XCTAssertEqual(me2.hubId, reg.hubId)

        // a wrong credential is one identical 401
        do {
            _ = try await HubClient(baseURL: base, credential: "dvc_wrong").me()
            XCTFail("expected 401")
        } catch let e as HubError { XCTAssertTrue(e.isUnauthorized) }
    }
}
