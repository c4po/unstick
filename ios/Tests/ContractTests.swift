import XCTest
import UserNotifications
@testable import Unstick

/// Runs the app's real client + queue against a real hub process. Skipped unless started by ios/scripts/contract-test.mjs,
/// which boots the hub, creates the account and the asks, and checks the hub's side afterwards.
final class ContractTests: XCTestCase {
    private func env(_ key: String) throws -> String {
        guard let v = ProcessInfo.processInfo.environment[key], !v.isEmpty else { throw XCTSkip("run via ios/scripts/contract-test.mjs") }
        return v
    }

    /// An agent, speaking plain HTTP exactly as a CLI would, to prove what the app's key management really does to it.
    private func agentAsk(_ base: URL, hubId: String, secret: String) async throws -> (status: Int, code: String?) {
        let r = try await agentAskReturningId(base, hubId: hubId, secret: secret, command: nil)
        return (r.status, r.code)
    }

    private func agentAskReturningId(_ base: URL, hubId: String, secret: String, command: String?) async throws -> (status: Int, code: String?, id: String?) {
        var req = URLRequest(url: base.appendingPathComponent("v1/asks"))
        req.httpMethod = "POST"
        req.setValue("Basic " + Data("\(hubId):\(secret)".utf8).base64EncodedString(), forHTTPHeaderField: "authorization")
        req.setValue("application/json", forHTTPHeaderField: "content-type")
        // unique every time: the hub deduplicates identical asks (200 instead of 201)
        let unique = UUID().uuidString
        req.httpBody = json(["type": "approval", "title": "contract probe \(unique)", "action": ["kind": "bash", "command": command ?? "echo \(unique)", "cwd": "/srv/app"]])
        let (data, resp) = try await URLSession.shared.data(for: req)
        let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
        let code = (obj?["error"] as? [String: Any])?["code"] as? String
        return ((resp as? HTTPURLResponse)?.statusCode ?? 0, code, obj?["id"] as? String)
    }

    /// The notification extension's whole job, against a real hub: a generic minimal push in, the real notification out.
    func testNotificationContentAgainstTheRealHub() async throws {
        let baseString = try env("UNSTICK_CONTRACT_URL")
        let base = try XCTUnwrap(URL(string: baseString))
        let reg = try await HubClient(baseURL: base, credential: nil).register(deviceName: "contract nse", apnsToken: nil, apnsEnv: "sandbox", registerToken: nil)
        let app = HubClient(baseURL: base, credential: reg.device.credential)
        let made = try await agentAskReturningId(base, hubId: reg.hubId, secret: reg.agentKey.secret, command: "terraform plan -out=tfplan")
        XCTAssertEqual(made.status, 201)
        let askId = try XCTUnwrap(made.id)
        let ask = try await app.ask(askId)

        func push(_ id: String) -> UNNotificationContent {
            let c = UNMutableNotificationContent()
            c.title = "Unstick"
            c.body = "有新的请求，点开查看"
            c.categoryIdentifier = PushCategory.open
            c.userInfo = ["aps": ["mutable-content": 1], "hub": ["v": 1, "id": id, "type": "approval", "nonce": ask.nonce ?? "", "risk": ask.risk, "min": true, "category": "APPROVAL"]]
            return c
        }
        let builder = PushContentBuilder(config: { (base, reg.device.credential) }, language: "zh")

        // the real ask becomes the real notification
        let (out, outcome) = await builder.build(push(askId))
        XCTAssertEqual(outcome, .rendered)
        XCTAssertTrue(out.title.hasPrefix("contract probe"), out.title)
        XCTAssertTrue(out.subtitle.contains("default"), out.subtitle)
        XCTAssertTrue(out.subtitle.hasSuffix("#" + (ask.bindingCode ?? "?")), out.subtitle)
        XCTAssertTrue(out.body.contains("terraform plan -out=tfplan"), out.body)
        XCTAssertTrue(out.body.contains("在 app 目录"), out.body)
        XCTAssertEqual(out.categoryIdentifier, ask.risk == "high" ? PushCategory.approvalHigh : ask.risk == "medium" ? PushCategory.approvalUnlock : PushCategory.approval)

        // a wrong credential: the hub says 401 and the notification stays generic
        let bad = PushContentBuilder(config: { (base, "dvc_wrong") }, language: "zh")
        let (generic, badOutcome) = await bad.build(push(askId))
        guard case .fetchFailed = badOutcome else { return XCTFail("expected fetchFailed, got \(badOutcome)") }
        XCTAssertEqual(generic.categoryIdentifier, PushCategory.open)

        // someone else's ask id (or one that does not exist) is a 404, never content
        let (_, unknown) = await builder.build(push("ask_00000000000000000000000000"))
        guard case .fetchFailed = unknown else { return XCTFail("expected fetchFailed, got \(unknown)") }

        // once it is answered the extension offers nothing to approve
        _ = try await app.answer(QueuedAnswer(askId: askId, nonce: try XCTUnwrap(ask.nonce), action: "decline", optionId: "deny", text: nil, via: "app", idempotencyKey: UUID().uuidString, createdAt: Date()))
        let (late, lateOutcome) = await builder.build(push(askId))
        XCTAssertEqual(lateOutcome, .notPending)
        XCTAssertEqual(late.categoryIdentifier, PushCategory.open)
    }

    func testTestRequestAgainstTheRealHub() async throws {
        let baseString = try env("UNSTICK_CONTRACT_URL")
        let base = try XCTUnwrap(URL(string: baseString))
        let reg = try await HubClient(baseURL: base, credential: nil).register(deviceName: "contract test-request", apnsToken: nil, apnsEnv: "sandbox", registerToken: nil)
        let app = HubClient(baseURL: base, credential: reg.device.credential)

        let sent = try await app.sendTestRequest(type: "choice")
        let pending = try await app.pending()
        let ask = try XCTUnwrap(pending.first { $0.id == sent.id }, "the sample is in the device's pending list")
        XCTAssertEqual(ask.type, "choice")
        XCTAssertEqual(ask.origin?.keyName, "Unstick test")
        XCTAssertEqual(ask.options?.count, 3)

        // the same sample again while it waits is not a second request
        let again = try await app.sendTestRequest(type: "choice")
        XCTAssertEqual(again.id, sent.id)
        XCTAssertEqual(again.deduplicated, true)

        // the hidden sender is not one of the account's keys, and an unknown type is refused
        let me = try await app.me()
        XCTAssertEqual(me.keys?.map(\.name), ["default"])
        do { _ = try await app.sendTestRequest(type: "notify"); XCTFail("notify is not a test type") }
        catch let e as HubError { XCTAssertEqual(e.status, 400) }

        // and it can be answered like any other ask, through the same queue code path
        let view = try await app.ask(sent.id)
        let opt = try XCTUnwrap(view.options?.first)
        let q = QueuedAnswer(askId: sent.id, nonce: try XCTUnwrap(view.nonce), action: "accept", optionId: opt.id, text: nil, via: "app", idempotencyKey: UUID().uuidString, createdAt: Date())
        _ = try await app.answer(q)
        let done = try await app.ask(sent.id)
        XCTAssertEqual(done.status, "answered")
    }

    func testAccountManagementAgainstTheRealHub() async throws {
        let baseString = try env("UNSTICK_CONTRACT_URL")
        let base = try XCTUnwrap(URL(string: baseString))
        // its own account, so the asks it creates do not disturb the other test's pending list
        let reg = try await HubClient(baseURL: base, credential: nil).register(deviceName: "contract keys", apnsToken: nil, apnsEnv: "sandbox", registerToken: nil)
        let app = HubClient(baseURL: base, credential: reg.device.credential)
        let hubId = reg.hubId

        // the account as the app will draw it
        var me = try await app.me()
        XCTAssertEqual(me.keys?.map(\.name), ["default"])
        XCTAssertEqual(me.devices?.map(\.isCurrent), [true])

        // create a key; the agent can use it at once
        let made = try await app.createKey(name: "contract-agent", scope: "ask")
        var (status, _) = try await agentAsk(base, hubId: hubId, secret: made.secret)
        XCTAssertEqual(status, 201)
        me = try await app.me()
        XCTAssertEqual(Set(me.keys?.map(\.name) ?? []), ["default", "contract-agent"])
        XCTAssertNotNil(me.keys?.first { $0.name == "contract-agent" }?.lastUsedAt, "the app can show when a key was last used")
        do { _ = try await app.createKey(name: "contract-agent", scope: "ask"); XCTFail("duplicate name") }
        catch let e as HubError { XCTAssertEqual(e.code, "name_taken") }

        // pause refuses new asks; resume restores them
        let paused = try await app.pauseKey(made.id, paused: true)
        XCTAssertTrue(paused.paused)
        (status, _) = try await agentAsk(base, hubId: hubId, secret: made.secret)
        XCTAssertEqual(status, 403)
        _ = try await app.pauseKey(made.id, paused: false)
        (status, _) = try await agentAsk(base, hubId: hubId, secret: made.secret)
        XCTAssertEqual(status, 201)

        // rotation: the new secret works, the old one still does for the overlap window
        let rotated = try await app.rotateKey(made.id)
        XCTAssertNotEqual(rotated.secret, made.secret)
        XCTAssertNotNil(rotated.oldKeyValidUntil)
        (status, _) = try await agentAsk(base, hubId: hubId, secret: rotated.secret)
        XCTAssertEqual(status, 201)
        (status, _) = try await agentAsk(base, hubId: hubId, secret: made.secret)
        XCTAssertEqual(status, 201, "old key is valid during the overlap")
        me = try await app.me()
        XCTAssertNotNil(me.keys?.first { $0.id == made.id }?.rotationEnds)

        // the account-wide off switch
        try await app.setPaused(true)
        (status, _) = try await agentAsk(base, hubId: hubId, secret: rotated.secret)
        XCTAssertEqual(status, 409)
        let pausedMe = try await app.me()
        XCTAssertTrue(pausedMe.paused)
        try await app.setPaused(false)
        (status, _) = try await agentAsk(base, hubId: hubId, secret: rotated.secret)
        XCTAssertEqual(status, 201)

        // away mode
        try await app.setAway(true, forSeconds: 3600)
        me = try await app.me()
        XCTAssertTrue(me.away)
        XCTAssertNotNil(me.awayEnd)
        try await app.setAway(false)
        let backMe = try await app.me()
        XCTAssertFalse(backMe.away)

        // the AirPods announce preference is stored on the hub and returned with the account
        let beforeAnnounce = try await app.me()
        XCTAssertEqual(beforeAnnounce.announce, false)
        try await app.setAnnounce(true)
        let afterAnnounce = try await app.me()
        XCTAssertEqual(afterAnnounce.announce, true)
        try await app.setAnnounce(false)

        // revoking kills the key for good
        try await app.revokeKey(made.id)
        (status, _) = try await agentAsk(base, hubId: hubId, secret: rotated.secret)
        XCTAssertEqual(status, 401)
        let afterRevoke = try await app.me()
        XCTAssertEqual(afterRevoke.keys?.map(\.name), ["default"])

        // the only device cannot be removed (the app must never strand an account)
        let meNow = try await app.me()
        let only = try XCTUnwrap(meNow.devices?.first)
        do { try await app.removeDevice(only.id); XCTFail("last device") }
        catch let e as HubError { XCTAssertEqual(e.code, "last_device") }

        // deleting the account: the phone's own credential stops working, and so does the default key
        let defaultKey = reg.agentKey.secret
        (status, _) = try await agentAsk(base, hubId: hubId, secret: defaultKey)
        XCTAssertEqual(status, 201)
        try await app.deleteAccount()
        do { _ = try await app.me(); XCTFail("credential should be dead") }
        catch let e as HubError { XCTAssertTrue(e.isUnauthorized) }
        (status, _) = try await agentAsk(base, hubId: hubId, secret: defaultKey)
        XCTAssertEqual(status, 401)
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
