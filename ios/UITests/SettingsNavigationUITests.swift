import XCTest

/// Drives the real app in the simulator against a throw-away hub. Skipped unless started by ios/scripts/ui-test.mjs,
/// which boots the hub, signs an account up and hands the app its URL and credential.
final class SettingsNavigationUITests: XCTestCase {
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

    private func dump(_ app: XCUIApplication, _ label: String) {
        let bars = app.navigationBars.allElementsBoundByIndex.map(\.identifier)
        print("UITREE \(label): navigationBars=\(bars) buttons=\(app.buttons.allElementsBoundByIndex.prefix(12).map(\.label))")
    }

    private func bar(_ app: XCUIApplication, _ title: String, timeout: TimeInterval = 5) -> Bool {
        app.navigationBars[title].waitForExistence(timeout: timeout)
    }

    private func openKeys(_ app: XCUIApplication) {
        let gear = app.buttons["open-settings"]
        XCTAssertTrue(gear.waitForExistence(timeout: 15), "the ask list never appeared")
        gear.tap()
        XCTAssertTrue(bar(app, "设置"), "settings did not open")
        app.staticTexts["Agent 密钥"].tap()
        XCTAssertTrue(bar(app, "Agent 密钥"), "the key list did not open")
    }

    /// One tap on a key opens ITS detail page, once; Back goes to the list, Back again to settings.
    func testTappingAKeyOpensItsDetailOnce() throws {
        let app = try launch()
        openKeys(app)
        let row = app.staticTexts["codex-test"]
        XCTAssertTrue(row.waitForExistence(timeout: 10), "the seeded key is not listed")
        dump(app, "list")
        row.tap()
        Thread.sleep(forTimeInterval: 1.5)
        print("UITREE after tap: statics=\(app.staticTexts.allElementsBoundByIndex.prefix(20).map(\.label)) switches=\(app.switches.allElementsBoundByIndex.map(\.label))")
        dump(app, "after tap")
        XCTAssertTrue(bar(app, "codex-test"), "tapping a key did not open its detail page")
        dump(app, "detail")
        XCTAssertTrue(app.switches["暂停这把密钥"].exists || app.staticTexts["暂停这把密钥"].exists, "detail page content missing")
        app.navigationBars["codex-test"].buttons.firstMatch.tap()   // Back
        XCTAssertTrue(bar(app, "Agent 密钥"), "Back from the detail should show the key list")
        dump(app, "after back 1")
        app.navigationBars["Agent 密钥"].buttons.firstMatch.tap()   // Back
        XCTAssertTrue(bar(app, "设置"), "second Back should reach settings")
        dump(app, "after back 2")
    }

    /// Creating a key: the secret page appears once, and closing it closes the form too, leaving the new key in the list.
    func testCreatingAKeyShowsTheSecretOnceThenReturnsToTheList() throws {
        let app = try launch()
        openKeys(app)
        app.buttons["新建密钥"].tap()
        XCTAssertTrue(bar(app, "新建密钥"), "the form did not open")
        let field = app.textFields.firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText("ui-made")
        app.buttons["创建"].tap()
        XCTAssertTrue(app.buttons["我已保存，继续"].waitForExistence(timeout: 10), "the one-time secret page did not appear")
        print("UITREE secret page: statics=\(app.staticTexts.allElementsBoundByIndex.prefix(10).map(\.label))")
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label BEGINSWITH 'ahk_'")).firstMatch.exists, "the secret is shown")
        app.buttons["我已保存，继续"].tap()
        XCTAssertTrue(bar(app, "Agent 密钥"), "closing the secret page should leave the form too")
        // the sheet is still animating away for a moment on a slow runner, so wait for it instead of looking once
        XCTAssertTrue(app.navigationBars["新建密钥"].waitForNonExistence(timeout: 10), "the new-key form should be gone")
        XCTAssertTrue(app.staticTexts["ui-made"].waitForExistence(timeout: 5), "the new key is not in the list")
        dump(app, "after create")
    }

    /// Rotating from the detail page: confirm, one-time secret, and we are still on that key's page afterwards.
    func testRotatingShowsANewSecretAndStaysOnTheKey() throws {
        let app = try launch()
        openKeys(app)
        app.staticTexts["codex-test"].tap()
        XCTAssertTrue(bar(app, "codex-test"))
        app.buttons["轮换密钥…"].tap()
        let confirm = app.buttons["轮换"]
        XCTAssertTrue(confirm.waitForExistence(timeout: 5), "no confirmation dialog")
        confirm.tap()
        XCTAssertTrue(app.buttons["我已保存，继续"].waitForExistence(timeout: 10), "the rotated secret page did not appear")
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label BEGINSWITH 'ahk_'")).firstMatch.exists)
        app.buttons["我已保存，继续"].tap()
        XCTAssertTrue(bar(app, "codex-test"), "after the secret page we should be back on the key's page")
        dump(app, "after rotate")
    }
}
