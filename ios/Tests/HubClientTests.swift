import XCTest
@testable import Unstick

final class HubClientTests: XCTestCase {
    override func setUp() { StubURLProtocol.reset() }

    private func client(credential: String? = "dvc_TEST") -> HubClient {
        HubClient(baseURL: URL(string: "http://hub.test:8080")!, credential: credential, session: StubURLProtocol.session)
    }

    func testNormalizeURL() {
        XCTAssertEqual(HubClient.normalizeURL("192.168.2.52:8080")?.absoluteString, "http://192.168.2.52:8080")
        XCTAssertEqual(HubClient.normalizeURL("mac.local:8080/")?.absoluteString, "http://mac.local:8080")
        XCTAssertEqual(HubClient.normalizeURL("localhost:8080")?.absoluteString, "http://localhost:8080")
        XCTAssertEqual(HubClient.normalizeURL("unstick.example.com")?.absoluteString, "https://unstick.example.com")
        XCTAssertEqual(HubClient.normalizeURL("  https://unstick.example.com///")?.absoluteString, "https://unstick.example.com")
        XCTAssertEqual(HubClient.normalizeURL("172.20.1.5")?.absoluteString, "http://172.20.1.5")
        XCTAssertEqual(HubClient.normalizeURL("172.40.1.5")?.absoluteString, "https://172.40.1.5", "172.32+ is not private")
        XCTAssertNil(HubClient.normalizeURL(""))
        XCTAssertNil(HubClient.normalizeURL("ftp://example.com"))
        XCTAssertNil(HubClient.normalizeURL("https://"))
    }

    func testPendingSendsBearerAndQuery() async throws {
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-list")) }
        let asks = try await client().pending()
        XCTAssertEqual(asks.count, 3)
        let req = try XCTUnwrap(StubURLProtocol.seen.first?.request)
        XCTAssertEqual(req.httpMethod, "GET")
        XCTAssertEqual(req.url?.path, "/v1/asks")
        XCTAssertEqual(req.url?.query, "status=pending")
        XCTAssertEqual(req.value(forHTTPHeaderField: "authorization"), "Bearer dvc_TEST")
    }

    func testAnswerBody() async throws {
        StubURLProtocol.handler = { _ in (200, try Fixture.data("ask-approval-declined")) }
        let q = QueuedAnswer(askId: "ask_X", nonce: "n0nce", action: "accept", optionId: "allow", text: nil, via: "notification", idempotencyKey: "idem-1", createdAt: Date())
        _ = try await client().answer(q)
        let seen = try XCTUnwrap(StubURLProtocol.seen.first)
        XCTAssertEqual(seen.request.httpMethod, "POST")
        XCTAssertEqual(seen.request.url?.path, "/v1/asks/ask_X/answer")
        let b = jsonBody(seen.body)
        XCTAssertEqual(b["nonce"] as? String, "n0nce")
        XCTAssertEqual(b["action"] as? String, "accept")
        XCTAssertEqual(b["option_id"] as? String, "allow")
        XCTAssertEqual(b["idempotency_key"] as? String, "idem-1")
        XCTAssertEqual(b["via"] as? String, "notification")
        XCTAssertNil(b["text"])
    }

    func testSendTestRequestPostsTheTypeWithTheDeviceCredential() async throws {
        StubURLProtocol.handler = { _ in (201, json(["id": "ask_TEST", "status": "pending"])) }
        let r = try await client().sendTestRequest(type: "choice", language: "en")
        XCTAssertEqual(r.id, "ask_TEST")
        XCTAssertNil(r.deduplicated)
        let seen = try XCTUnwrap(StubURLProtocol.seen.first)
        XCTAssertEqual(seen.request.httpMethod, "POST")
        XCTAssertEqual(seen.request.url?.path, "/v1/test-request")
        XCTAssertEqual(seen.request.value(forHTTPHeaderField: "authorization"), "Bearer dvc_TEST")
        XCTAssertEqual(jsonBody(seen.body)["type"] as? String, "choice")
        XCTAssertEqual(jsonBody(seen.body)["lang"] as? String, "en", "the sample is written in the app's language")
    }

    func testSendTestRequestWithoutALanguageLeavesItToTheHub() async throws {
        StubURLProtocol.handler = { _ in (201, json(["id": "ask_TEST", "status": "pending"])) }
        _ = try await client().sendTestRequest()
        let seen = try XCTUnwrap(StubURLProtocol.seen.first)
        XCTAssertNil(jsonBody(seen.body)["lang"])
    }

    func testSendTestRequestReportsAnAlreadyWaitingSample() async throws {
        StubURLProtocol.handler = { _ in (200, json(["id": "ask_TEST", "status": "pending", "deduplicated": true])) }
        let r = try await client().sendTestRequest()
        XCTAssertEqual(r.deduplicated, true)
        XCTAssertEqual(jsonBody(try XCTUnwrap(StubURLProtocol.seen.first).body)["type"] as? String, "approval", "default type")
    }

    func testSendTestRequestRateLimitIsAHubError() async {
        StubURLProtocol.handler = { _ in (429, json(["error": ["code": "rate_limited", "message": "too many test requests"]])) }
        do {
            _ = try await client().sendTestRequest()
            XCTFail("expected an error")
        } catch let e as HubError {
            XCTAssertEqual(e.status, 429)
            XCTAssertEqual(e.code, "rate_limited")
        } catch { XCTFail("wrong error \(error)") }
    }

    func testErrorEnvelopeBecomesHubError() async {
        StubURLProtocol.handler = { _ in (409, json(["error": ["code": "already_answered", "message": "this ask is already answered"]])) }
        do {
            _ = try await client().ask("ask_X")
            XCTFail("expected an error")
        } catch let e as HubError {
            XCTAssertEqual(e.status, 409)
            XCTAssertEqual(e.code, "already_answered")
            XCTAssertTrue(e.isSettled)
        } catch { XCTFail("wrong error \(error)") }
    }

    func testNonJsonErrorStillBecomesHubError() async {
        StubURLProtocol.handler = { _ in (502, Data("<html>bad gateway</html>".utf8)) }
        do {
            _ = try await client().me()
            XCTFail("expected an error")
        } catch let e as HubError {
            XCTAssertEqual(e.status, 502)
            XCTAssertFalse(e.isSettled)
        } catch { XCTFail("wrong error \(error)") }
    }

    func testRegisterIsUnauthenticatedAndCarriesTheInvitation() async throws {
        StubURLProtocol.handler = { _ in (201, try Fixture.data("register")) }
        let r = try await client(credential: "dvc_SHOULD_NOT_BE_SENT").register(deviceName: "My iPhone", apnsToken: "ab12", apnsEnv: "sandbox", registerToken: "invite-1")
        XCTAssertTrue(r.device.credential.hasPrefix("dvc_"))
        let seen = try XCTUnwrap(StubURLProtocol.seen.first)
        XCTAssertNil(seen.request.value(forHTTPHeaderField: "authorization"))
        XCTAssertEqual(seen.request.value(forHTTPHeaderField: "x-register-token"), "invite-1")
        let b = jsonBody(seen.body)
        XCTAssertEqual(b["device_name"] as? String, "My iPhone")
        XCTAssertEqual(b["apns_token"] as? String, "ab12")
        XCTAssertEqual(b["apns_env"] as? String, "sandbox")
    }

    func testRegisterWithoutTokenOmitsApnsFields() async throws {
        StubURLProtocol.handler = { _ in (201, try Fixture.data("register")) }
        _ = try await client(credential: nil).register(deviceName: "x", apnsToken: nil, apnsEnv: "sandbox", registerToken: "")
        let seen = try XCTUnwrap(StubURLProtocol.seen.first)
        XCTAssertNil(seen.request.value(forHTTPHeaderField: "x-register-token"))
        XCTAssertNil(jsonBody(seen.body)["apns_token"])
    }
}
