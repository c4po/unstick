import XCTest
@testable import Unstick

final class BuildConfigTests: XCTestCase {
    func testUsesTheConfiguredHub() {
        XCTAssertEqual(BuildConfig.defaultHubURL(["UnstickDefaultHubURL": "https://hub.example.com"]), "https://hub.example.com")
        XCTAssertEqual(BuildConfig.defaultHubURL(["UnstickDefaultHubURL": "  https://hub.example.com\n"]), "https://hub.example.com")
    }

    func testEmptyMissingOrBrokenMeansNoDefault() {
        XCTAssertEqual(BuildConfig.defaultHubURL(["UnstickDefaultHubURL": ""]), "")
        XCTAssertEqual(BuildConfig.defaultHubURL(["UnstickDefaultHubURL": "   "]), "")
        XCTAssertEqual(BuildConfig.defaultHubURL([:]), "")
        XCTAssertEqual(BuildConfig.defaultHubURL(nil), "")
        XCTAssertEqual(BuildConfig.defaultHubURL(["UnstickDefaultHubURL": "$(UNSTICK_DEFAULT_HUB_URL)"]), "")
        XCTAssertEqual(BuildConfig.defaultHubURL(["UnstickDefaultHubURL": 42]), "")
    }

    func testDebugBuildsOfTheAppHaveNoDefault() {
        // Tests run against the Debug build, which must not prefill an address (the UI tests and the contract tests type their own).
        #if DEBUG
        XCTAssertEqual(BuildConfig.defaultHubURL(), "")
        #endif
    }
}
