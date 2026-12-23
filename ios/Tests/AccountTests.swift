import XCTest
@testable import Unstick

/// Key management, pause/away, devices and account deletion: what the app sends, and how it reads the hub's answers.
final class AccountTests: XCTestCase {
    override func setUp() { StubURLProtocol.reset() }

    private func client() -> HubClient {
        HubClient(baseURL: URL(string: "http://hub.test:8080")!, credential: "dvc_TEST", session: StubURLProtocol.session)
    }

    private func lastRequest() throws -> (method: String, path: String, body: [String: Any], auth: String?) {
        let seen = try XCTUnwrap(StubURLProtocol.seen.last)
        return (seen.request.httpMethod ?? "", seen.request.url?.path ?? "", jsonBody(seen.body), seen.request.value(forHTTPHeaderField: "authorization"))
    }

    // MARK: decoding (fixtures are real hub responses)

    func testMeDecodesKeysDevicesAndAway() throws {
        let me = try Fixture.decode(MeResponse.self, "me")
        XCTAssertEqual(me.keys?.map(\.name), ["default", "codex@laptop"])
        XCTAssertEqual(me.keys?.map(\.scope), ["ask", "notify_only"])
        XCTAssertEqual(me.keys?[0].canAsk, true)
        XCTAssertEqual(me.keys?[1].canAsk, false)
        XCTAssertEqual(me.devices?.count, 1)
        XCTAssertEqual(me.devices?[0].isCurrent, true, "the hub marks the device that asked")
        XCTAssertEqual(me.usage?.pending, 0)
        XCTAssertTrue(me.away)
        XCTAssertNotNil(me.awayEnd)
        XCTAssertFalse(me.paused)
    }

    func testAgentSideMeStillDecodes() throws {
        // an agent key sees no account lists; the same type has to cope
        let data = json(["hub_id": "AAAA-BBBB-CCC", "paused": false, "away": false, "away_until": NSNull(), "key": ["id": "key_X", "name": "k"]])
        let me = try HubClient.decoder.decode(MeResponse.self, from: data)
        XCTAssertNil(me.keys)
        XCTAssertNil(me.devices)
        XCTAssertNil(me.awayEnd)
    }

    func testKeySecretsDecodeAndNeverComeFromTheList() throws {
        let created = try Fixture.decode(KeySecret.self, "key-created")
        XCTAssertEqual(created.name, "codex@laptop")
        XCTAssertEqual(created.scope, "notify_only")
        XCTAssertTrue(created.secret.hasPrefix("ahk_"))
        XCTAssertNotNil(created.hubId)
        let rotated = try Fixture.decode(KeySecret.self, "key-rotated")
        XCTAssertNotNil(rotated.oldKeyValidUntil)
        let paused = try Fixture.decode(KeyInfo.self, "key-paused")
        XCTAssertTrue(paused.paused)
        XCTAssertNotNil(paused.rotationEnds)
        // the account listing carries no secret field at all
        let raw = try String(data: Fixture.data("me"), encoding: .utf8) ?? ""
        XCTAssertFalse(raw.contains("secret"))
        XCTAssertFalse(raw.contains("ahk_"))
    }

    func testIssuedKeyExplainsRotation() throws {
        let rotated = try Fixture.decode(KeySecret.self, "key-rotated")
        let issued = IssuedKey(secret: rotated, hubId: "AAAA-BBBB-CCC", rotated: true)
        XCTAssertEqual(issued.hubId, "AAAA-BBBB-CCC", "falls back to the account's id when the hub does not repeat it")
        XCTAssertNotNil(issued.note, "after a rotation the human is told how long the old key still works")
        let fresh = IssuedKey(secret: try Fixture.decode(KeySecret.self, "key-created"), hubId: "ignored", rotated: false)
        XCTAssertNil(fresh.note)
        XCTAssertEqual(fresh.agentLabel, "codex@laptop")
        XCTAssertNotEqual(issued.id, fresh.id)
    }

    func testSignUpKeyIsAnIssuedKey() throws {
        let r = try Fixture.decode(RegisterResponse.self, "register")
        let k = IssuedKey(register: r)
        XCTAssertEqual(k.hubId, r.hubId)
        XCTAssertEqual(k.secret, r.agentKey.secret)
    }

    // MARK: requests

    func testCreateKeyRequest() async throws {
        StubURLProtocol.handler = { _ in (201, try Fixture.data("key-created")) }
        let k = try await client().createKey(name: "codex@laptop", scope: "notify_only")
        let r = try lastRequest()
        XCTAssertEqual(r.method, "POST")
        XCTAssertEqual(r.path, "/v1/keys")
        XCTAssertEqual(r.body["name"] as? String, "codex@laptop")
        XCTAssertEqual(r.body["scope"] as? String, "notify_only")
        XCTAssertEqual(r.auth, "Bearer dvc_TEST")
        XCTAssertTrue(k.secret.hasPrefix("ahk_"))
    }

    func testRotatePauseRevokeRequests() async throws {
        StubURLProtocol.handler = { _ in (200, try Fixture.data("key-rotated")) }
        _ = try await client().rotateKey("key_ABC")
        var r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["POST", "/v1/keys/key_ABC/rotate"])

        StubURLProtocol.handler = { _ in (200, try Fixture.data("key-paused")) }
        let k = try await client().pauseKey("key_ABC", paused: true)
        r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["POST", "/v1/keys/key_ABC/pause"])
        XCTAssertEqual(r.body["paused"] as? Bool, true)
        XCTAssertTrue(k.paused)

        StubURLProtocol.handler = { _ in (200, json(["ok": true])) }
        try await client().revokeKey("key_ABC")
        r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["DELETE", "/v1/keys/key_ABC"])
    }

    func testPauseAndAwayRequests() async throws {
        StubURLProtocol.handler = { _ in (200, json(["paused": true])) }
        try await client().setPaused(true)
        var r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["POST", "/v1/pause"])
        XCTAssertEqual(r.body["paused"] as? Bool, true)

        StubURLProtocol.handler = { _ in (200, json(["away": true, "away_until": "2027-01-15T12:00:00.000Z"])) }
        try await client().setAway(true, forSeconds: 4 * 3600)
        r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["PUT", "/v1/presence"])
        XCTAssertEqual(r.body["away"] as? Bool, true)
        XCTAssertEqual(r.body["for_sec"] as? Int, 14_400)

        try await client().setAway(true)
        XCTAssertNil(try lastRequest().body["for_sec"], "no duration = until switched off")
        try await client().setAway(false, forSeconds: 60)
        XCTAssertNil(try lastRequest().body["for_sec"], "switching off never carries a duration")
    }

    func testAnnouncePreferenceRequest() async throws {
        StubURLProtocol.handler = { _ in (200, json(["announce": true])) }
        try await client().setAnnounce(true)
        var r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["PUT", "/v1/prefs"])
        XCTAssertEqual(r.body["announce"] as? Bool, true)
        try await client().setAnnounce(false)
        r = try lastRequest()
        XCTAssertEqual(r.body["announce"] as? Bool, false)
    }

    func testMeDecodesTheAnnouncePreferenceAndToleratesItsAbsence() throws {
        let base: [String: Any] = ["hub_id": "H-1", "paused": false, "away": false]
        let without = try HubClient.decoder.decode(MeResponse.self, from: json(base))
        XCTAssertNil(without.announce, "an older hub does not send it; the app greys the switch out")
        let with = try HubClient.decoder.decode(MeResponse.self, from: json(base.merging(["announce": true]) { $1 }))
        XCTAssertEqual(with.announce, true)
    }

    func testDeviceAndAccountRequests() async throws {
        StubURLProtocol.handler = { _ in (200, json(["ok": true])) }
        try await client().removeDevice("dev_ABC")
        var r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["DELETE", "/v1/devices/dev_ABC"])
        try await client().deleteAccount()
        r = try lastRequest()
        XCTAssertEqual([r.method, r.path], ["DELETE", "/v1/me"])
    }

    func testHubRefusalsSurfaceAsReadableErrors() async {
        StubURLProtocol.handler = { _ in (409, json(["error": ["code": "name_taken", "message": "a key with this name already exists"]])) }
        do {
            _ = try await client().createKey(name: "default", scope: "ask")
            XCTFail("expected an error")
        } catch let e as HubError {
            XCTAssertEqual(e.code, "name_taken")
            XCTAssertTrue(e.localizedDescription.contains("already exists"))
        } catch { XCTFail("wrong error \(error)") }
    }

    // MARK: deleting the account needs the id typed, however a human types it

    func testHubIdConfirmationIsForgiving() {
        let id = "K7M2-9QXR-4T3"
        XCTAssertEqual(DeleteAccountView.normalize("k7m2 9qxr 4t3"), DeleteAccountView.normalize(id))
        XCTAssertEqual(DeleteAccountView.normalize("K7M29QXR4T3"), DeleteAccountView.normalize(id))
        XCTAssertNotEqual(DeleteAccountView.normalize("K7M2-9QXR-4T"), DeleteAccountView.normalize(id))
        XCTAssertNotEqual(DeleteAccountView.normalize(""), DeleteAccountView.normalize(id))
    }
}
