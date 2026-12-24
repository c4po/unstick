import XCTest

/// "Send a test request": the first-run path an App Review tester (or a new user without an agent) takes.
/// Skipped unless started by ios/scripts/ui-test.mjs, like the other UI tests.
final class TestRequestUITests: XCTestCase {
    private func launch() throws -> XCUIApplication {
        let env = ProcessInfo.processInfo.environment
        guard let url = env["UNSTICK_UITEST_URL"], let cred = env["UNSTICK_UITEST_CRED"] else { throw XCTSkip("run via ios/scripts/ui-test.mjs") }
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchArguments += ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"]   // these tests assert the Chinese texts
        app.launchEnvironment["UNSTICK_UITEST_URL"] = url
        app.launchEnvironment["UNSTICK_UITEST_CRED"] = cred
        app.launch()
        return app
    }

    /// The hub of ui-test.mjs speaks Chinese (HUB_LANG default), so the sample's title is the zh one.
    private let approvalTitle = "Unstick 测试请求"
    private let choiceTitle = "测试问题：你会选哪一个？"

    func testTheEmptyListOffersATestRequestAndItShowsUp() throws {
        let app = try launch()
        let button = app.buttons["send-test-request"]
        XCTAssertTrue(button.waitForExistence(timeout: 15), "the empty state has no test-request button")
        button.tap()
        let row = app.staticTexts[approvalTitle]
        XCTAssertTrue(row.waitForExistence(timeout: 15), "the sample did not appear in the list")
        XCTAssertTrue(app.staticTexts["Unstick test"].exists, "the sample should be attributed to the built-in sender")
        XCTAssertTrue(button.waitForNonExistence(timeout: 10), "the empty state should be gone once there is a request")
        row.tap()
        let approve = app.buttons["批准"]
        XCTAssertTrue(approve.waitForExistence(timeout: 10), "the sample cannot be approved from its page")
        approve.tap()
        XCTAssertTrue(app.staticTexts["已批准"].waitForExistence(timeout: 10), "approving the sample did not settle it")
    }

    func testSettingsCanSendAChoiceSample() throws {
        let app = try launch()
        let gear = app.buttons["open-settings"]
        XCTAssertTrue(gear.waitForExistence(timeout: 15), "the ask list never appeared")
        gear.tap()
        let choice = app.buttons["test-choice"]
        XCTAssertTrue(choice.waitForExistence(timeout: 5), "settings has no 'try it' section")
        choice.tap()
        app.buttons["完成"].tap()
        let row = app.staticTexts[choiceTitle]
        XCTAssertTrue(row.waitForExistence(timeout: 15), "the choice sample did not appear in the list")
        // Answer it: it proves the options work, and it leaves the shared hub with nothing pending (the tests share one account).
        row.tap()
        let optionA = app.buttons["选项 A"]
        XCTAssertTrue(optionA.waitForExistence(timeout: 10), "the sample's options are not shown")
        optionA.tap()
        XCTAssertTrue(app.staticTexts["已回答"].waitForExistence(timeout: 10), "answering the sample did not settle it")
    }
}
