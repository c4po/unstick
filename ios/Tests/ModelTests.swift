import XCTest
@testable import Unstick

/// The fixtures are real device-API responses captured from the hub (see docs/API.md).
final class ModelTests: XCTestCase {
    func testApprovalDecodes() throws {
        let a = try Fixture.decode(Ask.self, "ask-approval-pending")
        XCTAssertTrue(a.id.hasPrefix("ask_"))
        XCTAssertEqual(a.type, "approval")
        XCTAssertTrue(a.isPending)
        XCTAssertEqual(a.risk, "low")
        XCTAssertEqual(a.action?.headline, "npm test")
        XCTAssertEqual(a.action?.cwd, "/srv/app")
        XCTAssertEqual(a.options?.map(\.id), ["allow", "deny"])
        XCTAssertEqual(a.options?.map(\.effect), ["allow", "deny"])
        XCTAssertNotNil(a.nonce)
        XCTAssertEqual(a.bindingCode?.count, 2)
        XCTAssertNotNil(a.expiry)
        XCTAssertEqual(a.origin?.keyName, "default")
    }

    func testChoiceAndTextDecode() throws {
        let c = try Fixture.decode(Ask.self, "ask-choice-pending")
        XCTAssertEqual(c.type, "choice")
        XCTAssertEqual(c.options?.map(\.label), ["Staging", "Production"])
        XCTAssertNotEqual(c.spec?.multi, true)
        let t = try Fixture.decode(Ask.self, "ask-text-pending")
        XCTAssertEqual(t.type, "text")
        XCTAssertEqual(t.spec?.text?.maxLen, 80)
    }

    func testSettledAskShowsItsOutcome() throws {
        let d = try Fixture.decode(Ask.self, "ask-approval-declined")
        XCTAssertFalse(d.isPending)
        XCTAssertEqual(d.answer?.action, "decline")
        XCTAssertEqual(d.answer?.human, true)
        XCTAssertNil(d.nonce, "the nonce is only sent while an ask is pending")
        XCTAssertEqual(AskDetailView.settledLine(d).1, "已拒绝")
    }

    func testListRegisterAndMe() throws {
        let list = try Fixture.decode(AskList.self, "ask-list")
        XCTAssertEqual(list.asks.count, 3)
        XCTAssertTrue(list.asks.allSatisfy(\.isPending))
        let r = try Fixture.decode(RegisterResponse.self, "register")
        XCTAssertTrue(r.agentKey.secret.hasPrefix("ahk_"))
        XCTAssertTrue(r.device.credential.hasPrefix("dvc_"))
        XCTAssertEqual(r.hubId.count, 13)  // K7M2-9QXR-4T3
        let me = try Fixture.decode(MeResponse.self, "me")
        XCTAssertEqual(me.hubId, r.hubId)
        XCTAssertFalse(me.paused)
    }

    func testIsoDatesWithAndWithoutFraction() {
        XCTAssertNotNil(Iso.parse("2027-01-15T08:05:00.000Z"))
        XCTAssertNotNil(Iso.parse("2027-01-15T08:05:00Z"))
        XCTAssertNil(Iso.parse("soon"))
    }
}
