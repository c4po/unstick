import Foundation

struct HubError: Error, LocalizedError, Equatable {
    var status: Int
    var code: String
    var message: String
    var errorDescription: String? { "\(message) (\(code))" }

    /// The ask is already settled (answered elsewhere, expired, withdrawn): retrying can never help.
    var isSettled: Bool { status == 409 && code.hasPrefix("already_") }
    var isUnauthorized: Bool { status == 401 }
}

private struct ErrorEnvelope: Decodable {
    struct Body: Decodable { var code: String; var message: String }
    var error: Body
}

/// Everything the app says to the hub. Stateless apart from the credential; `session` is injectable for tests.
struct HubClient {
    var baseURL: URL
    var credential: String?
    var session: URLSession = HubClient.defaultSession

    /// F27: a request made from a lock-screen action can sit in "waiting for connectivity" for ~8 s before the network
    /// path is usable, so be patient, but not forever.
    static let defaultSession: URLSession = {
        let c = URLSessionConfiguration.default
        c.waitsForConnectivity = true
        c.timeoutIntervalForRequest = 60
        c.timeoutIntervalForResource = 120
        return URLSession(configuration: c)
    }()

    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        return d
    }()

    // MARK: URL entry

    /// "192.168.2.52:8080" → http://…, "unstick.example.com" → https://…; anything that is not http(s) is rejected.
    static func normalizeURL(_ raw: String) -> URL? {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !s.isEmpty else { return nil }
        if !s.contains("://") {
            let host = s.split(separator: "/").first.map(String.init)?.split(separator: ":").first.map(String.init) ?? s
            let isLocal = host == "localhost" || host.hasSuffix(".local")
                || host.range(of: #"^(10\.|127\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)"#, options: .regularExpression) != nil
            s = (isLocal ? "http://" : "https://") + s
        }
        while s.hasSuffix("/") { s.removeLast() }
        guard let u = URL(string: s), let scheme = u.scheme?.lowercased(), ["http", "https"].contains(scheme), let host = u.host, !host.isEmpty else { return nil }
        return u
    }

    // MARK: transport

    func request<T: Decodable>(_ method: String, _ path: String, body: [String: Any]? = nil, headers: [String: String] = [:], auth: Bool = true) async throws -> T {
        guard let url = URL(string: path, relativeTo: baseURL.appendingPathComponent("/"))?.absoluteURL else {
            throw HubError(status: 0, code: "bad_url", message: String(localized: "无效的服务器地址"))
        }
        var req = URLRequest(url: url)
        req.httpMethod = method
        req.setValue("application/json", forHTTPHeaderField: "accept")
        if auth, let credential { req.setValue("Bearer \(credential)", forHTTPHeaderField: "authorization") }
        for (k, v) in headers { req.setValue(v, forHTTPHeaderField: k) }
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "content-type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body, options: [.sortedKeys])
        }
        let (data, resp) = try await session.data(for: req)
        let status = (resp as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(status) else {
            if let env = try? HubClient.decoder.decode(ErrorEnvelope.self, from: data) {
                throw HubError(status: status, code: env.error.code, message: env.error.message)
            }
            throw HubError(status: status, code: "http_\(status)", message: String(localized: "服务器返回 \(status)"))
        }
        return try HubClient.decoder.decode(T.self, from: data)
    }

    // MARK: endpoints

    func health() async throws { let _: OkResponse = try await request("GET", "healthz", auth: false) }

    func register(deviceName: String, apnsToken: String?, apnsEnv: String, registerToken: String?) async throws -> RegisterResponse {
        var body: [String: Any] = ["device_name": deviceName]
        if let apnsToken { body["apns_token"] = apnsToken; body["apns_env"] = apnsEnv }
        let headers = registerToken.flatMap { $0.isEmpty ? nil : ["x-register-token": $0] } ?? [:]
        return try await request("POST", "v1/register", body: body, headers: headers, auth: false)
    }

    func me() async throws -> MeResponse { try await request("GET", "v1/me") }

    // MARK: account (device credential only)

    func createKey(name: String, scope: String) async throws -> KeySecret {
        try await request("POST", "v1/keys", body: ["name": name, "scope": scope])
    }

    func rotateKey(_ id: String) async throws -> KeySecret { try await request("POST", "v1/keys/\(id)/rotate") }

    func pauseKey(_ id: String, paused: Bool) async throws -> KeyInfo {
        try await request("POST", "v1/keys/\(id)/pause", body: ["paused": paused])
    }

    func revokeKey(_ id: String) async throws { let _: OkResponse = try await request("DELETE", "v1/keys/\(id)") }

    /// The account-wide off switch: new asks are refused and agents fall back to their local prompts.
    func setPaused(_ paused: Bool) async throws { let _: OkResponse = try await request("POST", "v1/pause", body: ["paused": paused]) }

    /// Away mode only removes the push grace period. `forSeconds` nil = until switched off.
    func setAway(_ away: Bool, forSeconds: Int? = nil) async throws {
        var body: [String: Any] = ["away": away]
        if away, let forSeconds { body["for_sec"] = forSeconds }
        let _: OkResponse = try await request("PUT", "v1/presence", body: body)
    }

    /// Read every question I can answer out through AirPods (and let it break through Focus): the hub makes them time-sensitive.
    func setAnnounce(_ on: Bool) async throws { let _: OkResponse = try await request("PUT", "v1/prefs", body: ["announce": on]) }

    /// A sample ask ("approval" | "choice" | "text") from the hub's built-in "Unstick test" sender to this account's own devices,
    /// so the notification, the Watch and the answer flow can be tried without an agent. The sample is written in `language`
    /// ("en" | "zh"; the app passes the language of its own UI) so it matches what the person is reading.
    func sendTestRequest(type: String = "approval", language: String? = nil) async throws -> TestRequestResult {
        var body = ["type": type]
        if let language { body["lang"] = language }
        return try await request("POST", "v1/test-request", body: body)
    }

    func removeDevice(_ id: String) async throws { let _: OkResponse = try await request("DELETE", "v1/devices/\(id)") }

    func deleteAccount() async throws { let _: OkResponse = try await request("DELETE", "v1/me") }

    func pending() async throws -> [Ask] {
        let list: AskList = try await request("GET", "v1/asks?status=pending")
        return list.asks
    }

    func ask(_ id: String) async throws -> Ask { try await request("GET", "v1/asks/\(id)") }

    func setApnsToken(_ token: String, env: String, name: String?) async throws {
        var body: [String: Any] = ["apns_token": token, "apns_env": env]
        if let name { body["name"] = name }
        let _: OkResponse = try await request("PUT", "v1/devices", body: body)
    }

    func receipt(_ askId: String, kind: String) async throws {
        let _: Ask = try await request("POST", "v1/asks/\(askId)/receipts", body: ["kind": kind])
    }

    func answer(_ a: QueuedAnswer) async throws -> Ask {
        var body: [String: Any] = [
            "nonce": a.nonce,
            "action": a.action,
            "via": a.via,
            "by": "iphone",
            "idempotency_key": a.idempotencyKey,
        ]
        if let o = a.optionId { body["option_id"] = o }
        if let t = a.text { body["text"] = t }
        return try await request("POST", "v1/asks/\(a.askId)/answer", body: body)
    }
}
