import UserNotifications
import XCTest
@testable import Unstick

final class NotificationRouterTests: XCTestCase {
    private func userInfo(id: String = "ask_A9XVNYDFWS6F251G8Z0PR9T4SR", resolved: Bool = false) -> [AnyHashable: Any] {
        ["aps": [:], "hub": ["v": 1, "id": id, "nonce": "n0nce", "type": "approval", "risk": "low", "resolved": resolved]]
    }

    func testTappingTheBodyOpensTheAsk() {
        XCTAssertEqual(NotificationRouter.route(actionIdentifier: UNNotificationDefaultActionIdentifier, userInfo: userInfo()), .open(askId: "ask_A9XVNYDFWS6F251G8Z0PR9T4SR"))
    }

    func testTappingTheQuietReplacementAlsoOpensTheAsk() {
        XCTAssertEqual(NotificationRouter.route(actionIdentifier: UNNotificationDefaultActionIdentifier, userInfo: userInfo(resolved: true)), .open(askId: "ask_A9XVNYDFWS6F251G8Z0PR9T4SR"))
    }

    func testButtonsAnswer() {
        guard case .answer(let push, let button) = NotificationRouter.route(actionIdentifier: "allow", userInfo: userInfo()) else { return XCTFail("expected an answer route") }
        XCTAssertEqual(push.askId, "ask_A9XVNYDFWS6F251G8Z0PR9T4SR")
        XCTAssertEqual(push.nonce, "n0nce")
        XCTAssertEqual(button, "allow")
        guard case .answer(_, let deny) = NotificationRouter.route(actionIdentifier: "deny", userInfo: userInfo()) else { return XCTFail("expected an answer route") }
        XCTAssertEqual(deny, "deny")
    }

    func testEverythingElseIsIgnored() {
        XCTAssertEqual(NotificationRouter.route(actionIdentifier: UNNotificationDismissActionIdentifier, userInfo: userInfo()), .ignore(reason: "dismissed"))
        XCTAssertEqual(NotificationRouter.route(actionIdentifier: "mystery", userInfo: userInfo()), .ignore(reason: "unknown action mystery"))
        XCTAssertEqual(NotificationRouter.route(actionIdentifier: UNNotificationDefaultActionIdentifier, userInfo: ["aps": [:]]), .ignore(reason: "not an Unstick notification"))
    }
}

@MainActor
final class NavigationTests: XCTestCase {
    private func model() -> AppModel {
        AppModel(queue: AnswerQueue(fileURL: FileManager.default.temporaryDirectory.appendingPathComponent("nav-\(UUID().uuidString).json")),
                 defaults: UserDefaults(suiteName: "nav-\(UUID().uuidString)")!)
    }

    func testOpeningAnAskNavigatesEvenBeforeTheListExists() {
        let m = model()
        XCTAssertEqual(m.phase, .loading, "cold start: bootstrap has not finished, there is no list view yet")
        m.openAsk("ask_A")
        XCTAssertEqual(m.navPath, ["ask_A"], "the target is kept in the model, so the list lands on it when it appears")
    }

    func testOpeningAnotherAskReplacesTheCurrentOne() {
        let m = model()
        m.navPath = ["ask_A"]
        m.openAsk("ask_B")
        XCTAssertEqual(m.navPath, ["ask_B"])
    }

    func testOpeningAnAskClosesTheSettingsSheet() {
        let m = model()
        m.showSettings = true
        m.openAsk("ask_A")
        XCTAssertFalse(m.showSettings)
    }
}
