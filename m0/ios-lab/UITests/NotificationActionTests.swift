import XCTest

// M0 simulator harness: drives the lab app + SpringBoard to see what a notification banner offers and
// whether tapping an action reaches the app (and the network) while the app is in the BACKGROUND.
// It prints a lot (`M0|...` lines) on purpose: run with `xcodebuild test` and grep for "M0|".
//
// Env (via TEST_RUNNER_ prefix): TEST_RUNNER_M0_ENDPOINT=http://127.0.0.1:8099/act
final class NotificationActionTests: XCTestCase {
    let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")
    let app = XCUIApplication()
    var endpoint: String { ProcessInfo.processInfo.environment["M0_ENDPOINT"] ?? "http://127.0.0.1:8099/act" }

    override func setUp() { continueAfterFailure = true }

    func note(_ s: String) { print("M0|\(s)") }

    func allowIfAsked() {
        let allow = springboard.buttons["Allow"]
        if allow.waitForExistence(timeout: 1.5) { allow.tap(); note("permission alert: tapped Allow") }
        else { note("permission alert: none (already decided)") }
    }

    func buttonLabels(_ root: XCUIElement) -> [String] {
        root.buttons.allElementsBoundByIndex.map { $0.label }.filter { !$0.isEmpty }
    }

    /// Finds the notification banner on SpringBoard (identifier differs across iOS releases, so probe several).
    func findBanner(timeout: TimeInterval) -> XCUIElement? {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            // Only match OUR notification (other system banners, e.g. "Apple Intelligence", also exist on a fresh simulator).
            let mine = NSPredicate(format: "label CONTAINS 'Deploy build 4711'")
            for q in [springboard.otherElements.matching(mine).firstMatch,
                      springboard.buttons.matching(mine).firstMatch,
                      springboard.staticTexts.matching(mine).firstMatch] {
                if q.exists { return q }
            }
            usleep(300_000)
        }
        return nil
    }

    /// Fire `which` after a delay, send the app to the background, wait for the banner, report what it shows,
    /// expand it, report again, tap `actionTitle` (if given). Returns true if an action was tapped.
    @discardableResult
    func runScenario(_ which: String, expect: String, tap actionTitle: String?, text: String? = nil) -> Bool {
        app.launchArguments = ["-m0request", "1", "-m0fire", which, "-m0delay", "10", "-endpoint", endpoint]
        app.launch()
        allowIfAsked()
        // the notification fires 5 s after the (1.5 s delayed) schedule; go to background now
        XCUIDevice.shared.press(.home)
        note("[\(which)] app sent to background (state=\(app.state.rawValue)); polling for banner")
        // Poll cheaply for OUR banner, then act on it by COORDINATE (no re-resolution => no race with auto-dismiss).
        let mine = NSPredicate(format: "label CONTAINS 'Deploy build 4711'")
        let probe = springboard.buttons.matching(mine).firstMatch
        let t0 = Date()
        var seen = false
        while Date().timeIntervalSince(t0) < 25 { if probe.exists { seen = true; break } ; usleep(200_000) }
        note("[\(which)] banner seen=\(seen) after \(Int(Date().timeIntervalSince(t0) * 1000)) ms")
        if seen {
            let a = springboard.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.10))
            let b = springboard.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.45))
            a.press(forDuration: 0.05, thenDragTo: b)      // swipe down on the banner = expand to long-look
        }
        var expanded: [String] = Array(Set(springboard.buttons.allElementsBoundByIndex.map { $0.label }.filter { !$0.isEmpty })).sorted()
        note("[\(which)] buttons after swipe-down on banner: \(expanded)")
        // First long-press may only expand a stacked group; press the newest individual cell until action buttons show.
        for attempt in 1...2 where !expanded.contains(actionTitle ?? "") {
            let cell = springboard.descendants(matching: .any).matching(identifier: "ListCell").matching(mine).element(boundBy: 0)
            guard cell.waitForExistence(timeout: 3) else { note("[\(which)] attempt \(attempt): no ListCell"); break }
            cell.press(forDuration: 1.2)
            sleep(1)
            expanded = Array(Set(springboard.buttons.allElementsBoundByIndex.map { $0.label }.filter { !$0.isEmpty })).sorted()
            note("[\(which)] attempt \(attempt) buttons: \(expanded)")
            if let t = actionTitle, expanded.contains(t) { break }
        }
        guard let title = actionTitle else { return false }
        if !expanded.contains(title) { note("[\(which)] expected action '\(title)' missing; hierarchy:\n\(springboard.debugDescription)") }
        let btn = springboard.buttons[title]
        guard btn.waitForExistence(timeout: 3) else { note("[\(which)] action button '\(title)' not found"); return false }
        btn.tap()
        if let text {
            sleep(1)
            note("[\(which)] after tapping '\(title)': textFields=\(springboard.textFields.count) textViews=\(springboard.textViews.count) secure=\(springboard.secureTextFields.count) buttons=\(buttonLabels(springboard))")
            let field = [springboard.textFields.firstMatch, springboard.textViews.firstMatch].first { $0.exists }
            if let field {
                field.tap(); field.typeText(text)
                note("[\(which)] typed text; buttons now: \(buttonLabels(springboard))")
                let send = springboard.buttons["Send"]
                if send.waitForExistence(timeout: 2) { send.tap(); note("[\(which)] tapped Send") } else { note("[\(which)] no Send button; hierarchy:\n\(springboard.debugDescription)") }
            } else { note("[\(which)] NO text input found; hierarchy:\n\(springboard.debugDescription)") }
        }
        note("[\(which)] tapped '\(title)'")
        sleep(3) // let the background delegate + POST finish
        return true
    }

    func testT1_twoActions_tapApprove() { runScenario("two", expect: "approve", tap: "Approve") }
    func testT2_fourActions_listButtons() { runScenario("four", expect: "C", tap: "Option C") }
    func testT3_textInput() { runScenario("text", expect: "reply", tap: "Reply…", text: "too risky") }
    func testT5b_foregroundAction() { runScenario("fg", expect: "open", tap: "Open app") }
    func testT5_foregroundAction() { runScenario("fg", expect: "open", tap: "Background") }
}
