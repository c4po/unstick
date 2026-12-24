import XCTest

/// The whole app in English, against a throw-away hub: every screen is walked and every visible text, placeholder and button is
/// collected from the accessibility tree; none may contain Chinese. This is what an App Review tester with an English iPhone sees.
/// Skipped unless started by ios/scripts/ui-test.mjs, like the other UI tests.
final class EnglishUITests: XCTestCase {
    private func launch() throws -> XCUIApplication {
        let env = ProcessInfo.processInfo.environment
        guard let url = env["UNSTICK_UITEST_URL"], let cred = env["UNSTICK_UITEST_CRED"] else { throw XCTSkip("run via ios/scripts/ui-test.mjs") }
        continueAfterFailure = false
        let app = XCUIApplication()
        // The test scheme runs in Chinese (the other tests assert Chinese texts); this one asks for English.
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launchEnvironment["UNSTICK_UITEST_URL"] = url
        app.launchEnvironment["UNSTICK_UITEST_CRED"] = cred
        app.launch()
        return app
    }

    // MARK: collecting what is on screen

    private func texts(of app: XCUIApplication) -> Set<String> {
        var out = Set<String>()
        func walk(_ s: XCUIElementSnapshot) {
            for t in [s.label, s.title, s.placeholderValue, s.value as? String] { if let t, !t.isEmpty { out.insert(t) } }
            s.children.forEach(walk)
        }
        if let snapshot = try? app.snapshot() { walk(snapshot) }
        return out
    }

    /// Everything on the current screen, scrolling down `scrolls` times (lists only build the rows that are on screen).
    private func assertNoChinese(_ app: XCUIApplication, _ screen: String, scrolls: Int = 0) {
        var seen = texts(of: app)
        for _ in 0..<scrolls { app.swipeUp(); seen.formUnion(texts(of: app)) }
        for _ in 0..<scrolls { app.swipeDown() }
        let chinese = seen.filter { $0.range(of: "[\\u3400-\\u9fff]", options: .regularExpression) != nil }
        XCTAssertTrue(chinese.isEmpty, "\(screen): Chinese text in the English UI: \(chinese.sorted())")
        XCTAssertGreaterThan(seen.count, 2, "\(screen): nothing was collected, the check proved nothing")
        print("L10N \(screen): \(seen.count) texts, none Chinese")
    }

    private func bar(_ app: XCUIApplication, _ title: String) -> Bool { app.navigationBars[title].waitForExistence(timeout: 8) }

    // MARK: the walk

    func testEveryScreenReadsInEnglish() throws {
        let app = try launch()

        // 1. the empty list, then a sample request that the hub writes in the app's language
        let send = app.buttons["send-test-request"]
        XCTAssertTrue(send.waitForExistence(timeout: 15), "the empty list never appeared")
        XCTAssertTrue(app.staticTexts["No pending requests"].exists)
        XCTAssertTrue(texts(of: app).contains("No pending requests"), "the snapshot walk does not see what is on screen")
        assertNoChinese(app, "empty list")
        send.tap()
        let row = app.staticTexts["Test request from Unstick"]
        XCTAssertTrue(row.waitForExistence(timeout: 15), "the sample did not arrive in English")
        XCTAssertTrue(app.staticTexts["Unstick test"].exists)
        assertNoChinese(app, "list with a sample")

        // 2. its page, then answering it
        row.tap()
        XCTAssertTrue(app.buttons["Approve"].waitForExistence(timeout: 10))
        XCTAssertTrue(app.buttons["Deny"].exists)
        XCTAssertTrue(app.buttons["Decide later"].exists)
        XCTAssertTrue(app.staticTexts["Claimed by “Unstick test”"].exists, "the origin line is built by the app, not taken from the hub")
        assertNoChinese(app, "ask page")
        app.buttons["Approve"].tap()
        XCTAssertTrue(app.staticTexts["Approved"].waitForExistence(timeout: 10))
        assertNoChinese(app, "answered ask")
        app.navigationBars.buttons.firstMatch.tap()

        // 3. settings
        let gear = app.buttons["open-settings"]
        XCTAssertTrue(gear.waitForExistence(timeout: 10))
        gear.tap()
        XCTAssertTrue(bar(app, "Settings"))
        assertNoChinese(app, "settings", scrolls: 5)
        XCTAssertTrue(app.buttons["test-choice"].exists || app.buttons["Send a multiple-choice question"].exists)

        // 4. agent keys: list, one key, a new key and its one-time secret
        app.staticTexts["Agent keys"].tap()
        XCTAssertTrue(bar(app, "Agent keys"))
        assertNoChinese(app, "key list")
        app.staticTexts["codex-test"].tap()
        XCTAssertTrue(bar(app, "codex-test"))
        assertNoChinese(app, "key page", scrolls: 2)
        app.navigationBars["codex-test"].buttons.firstMatch.tap()
        app.buttons["New key"].tap()
        XCTAssertTrue(bar(app, "New key"))
        assertNoChinese(app, "new key form")
        let field = app.textFields.firstMatch
        field.tap()
        field.typeText("ui-english")
        app.buttons["Create"].tap()
        XCTAssertTrue(app.buttons["I've saved it, continue"].waitForExistence(timeout: 10))
        assertNoChinese(app, "one-time secret page", scrolls: 1)
        app.buttons["I've saved it, continue"].tap()
        XCTAssertTrue(bar(app, "Agent keys"))
        app.navigationBars["Agent keys"].buttons.firstMatch.tap()
        XCTAssertTrue(bar(app, "Settings"))

        // 5. delete-account page (not confirmed) and the disconnect dialog
        for _ in 0..<5 where !app.buttons["Delete account…"].isHittable { app.swipeUp() }
        app.buttons["Delete account…"].tap()
        XCTAssertTrue(bar(app, "Delete account"))
        assertNoChinese(app, "delete account page")
        app.navigationBars["Delete account"].buttons.firstMatch.tap()
        XCTAssertTrue(bar(app, "Settings"))
        for _ in 0..<5 where !app.buttons["Disconnect"].isHittable { app.swipeUp() }
        app.buttons["Disconnect"].tap()
        XCTAssertTrue(app.sheets.firstMatch.waitForExistence(timeout: 5), "no confirmation dialog")
        assertNoChinese(app, "disconnect dialog")
        app.sheets.firstMatch.buttons["Disconnect"].tap()

        // 6. onboarding (what a first launch shows), both modes
        XCTAssertTrue(bar(app, "Welcome to Unstick"), "disconnecting should lead back to onboarding")
        assertNoChinese(app, "onboarding: create account", scrolls: 1)
        app.buttons["Connect existing account"].tap()
        assertNoChinese(app, "onboarding: connect")
    }
}
