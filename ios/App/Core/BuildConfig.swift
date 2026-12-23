import Foundation

/// Build-time defaults baked into Info.plist (`UNSTICK_DEFAULT_HUB_URL` in ios/project.yml).
enum BuildConfig {
    /// The hosted hub a Release build suggests on the first screen; empty in Debug builds and when the value is missing or not a usable
    /// address (for example an unexpanded `$(…)`). The field stays editable, so self-hosting is unchanged.
    static func defaultHubURL(_ info: [String: Any]? = Bundle.main.infoDictionary) -> String {
        guard let raw = info?["UnstickDefaultHubURL"] as? String else { return "" }
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !s.isEmpty, !s.hasPrefix("$("), HubClient.normalizeURL(s) != nil else { return "" }
        return s
    }
}
