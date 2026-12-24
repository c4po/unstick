import Foundation

// Wire types for the hub's device API (docs/API.md). Decoded with `convertFromSnakeCase`; everything the app does not
// need to branch on is optional so a newer hub never breaks an older app.

struct AskAction: Codable, Equatable {
    var kind: String?
    var tool: String?
    var command: String?
    var cwd: String?
    var detail: String?

    /// The one line a human should read first.
    var headline: String { command ?? detail ?? tool ?? "" }
}

struct AskOption: Codable, Equatable, Identifiable {
    var id: String
    var label: String
    var effect: String?     // approval options: "allow" | "deny"
    var style: String?
}

struct AskSpec: Codable, Equatable {
    struct TextSpec: Codable, Equatable {
        var minLen: Int?
        var maxLen: Int?
        var placeholder: String?
    }
    var multi: Bool?
    var text: TextSpec?
}

struct AskOrigin: Codable, Equatable {
    var keyName: String?
    var label: String?
}

struct AskAnswer: Codable, Equatable {
    var action: String?
    var optionIds: [String]?
    var text: String?
    var comment: String?
    var human: Bool?
    var via: String?
    var at: String?
}

struct Ask: Codable, Equatable, Identifiable {
    var id: String
    var type: String
    var status: String
    var statusReason: String?
    var version: Int
    var title: String
    var body: String?
    var risk: String
    var action: AskAction?
    var options: [AskOption]?
    var spec: AskSpec?
    var bindingCode: String?
    var origin: AskOrigin?
    var createdAt: String?
    var expiresAt: String
    var ttlRemainingSec: Int?
    var nonce: String?
    var answer: AskAnswer?

    var isPending: Bool { status == "pending" }
    var isApproval: Bool { type == "approval" }
    var expiry: Date? { Iso.parse(expiresAt) }
    var isHighRisk: Bool { risk == "high" }
}

struct AskList: Codable {
    var asks: [Ask]
    var userSeq: Int?
}

struct RegisterResponse: Codable {
    struct Key: Codable { var id: String; var name: String; var scope: String; var secret: String }
    struct Device: Codable { var id: String; var credential: String }
    var hubId: String
    var agentKey: Key
    var device: Device
}

/// What the device sees of one agent key. The secret is never part of it (shown once, at creation/rotation).
struct KeyInfo: Codable, Equatable, Identifiable {
    var id: String
    var name: String
    var scope: String                 // "ask" | "notify_only"
    var paused: Bool
    var ratePerMin: Int?
    var dailyQuota: Int?
    var createdAt: String?
    var lastUsedAt: String?
    var lastUsedIp: String?
    var rotatingUntil: String?        // the previous secret still works until then

    var canAsk: Bool { scope == "ask" }
    var scopeLabel: String { canAsk ? String(localized: "可提问，也可发通知") : String(localized: "只能发通知（经 API 创建）") }
    var lastUsed: Date? { lastUsedAt.flatMap(Iso.parse) }
    var rotationEnds: Date? { rotatingUntil.flatMap(Iso.parse) }
}

struct DeviceInfo: Codable, Equatable, Identifiable {
    var id: String
    var name: String?
    var apnsEnv: String?
    var reachable: Bool
    var createdAt: String?
    var lastSeenAt: String?
    var current: Bool?                // the device that is asking (this phone)

    var isCurrent: Bool { current == true }
    var lastSeen: Date? { lastSeenAt.flatMap(Iso.parse) }
}

struct Usage: Codable, Equatable {
    var pending: Int   // (the hub also sends asks_24h; digits make snake-case decoding brittle and the app does not show it)
}

/// `GET /v1/me` as a device sees it. The account lists are absent when an agent key asks, hence optional.
struct MeResponse: Codable, Equatable {
    var hubId: String
    var paused: Bool
    var away: Bool
    var awayUntil: String?
    var keys: [KeyInfo]?
    var devices: [DeviceInfo]?
    var usage: Usage?
    var announce: Bool?     // newer hubs only: every answerable request is time-sensitive (Siri reads it on AirPods)

    var awayEnd: Date? { awayUntil.flatMap(Iso.parse) }
}

/// A new secret, returned exactly once: by creating a key (`scope`, `hubId`) or rotating it (`oldKeyValidUntil`).
struct KeySecret: Codable, Equatable {
    var id: String
    var name: String
    var scope: String?
    var secret: String
    var hubId: String?
    var oldKeyValidUntil: String?
}

/// Something the human must copy now, because the hub will never show it again.
struct IssuedKey: Identifiable, Equatable {
    var id: String
    var hubId: String
    var name: String
    var secret: String
    var agentLabel: String
    /// e.g. "the old key keeps working until …" after a rotation.
    var note: String?

    init(register r: RegisterResponse) {
        id = r.device.id
        hubId = r.hubId
        name = r.agentKey.name
        secret = r.agentKey.secret
        agentLabel = "claude-code@my-mac"
        note = nil
    }

    init(secret s: KeySecret, hubId fallbackHubId: String, rotated: Bool) {
        id = s.id + (rotated ? "-rotated" : "")
        hubId = s.hubId ?? fallbackHubId
        name = s.name
        secret = s.secret
        agentLabel = s.name
        if rotated, let until = s.oldKeyValidUntil.flatMap(Iso.parse) {
            note = String(localized: "旧密钥在 \(until.formatted(date: .abbreviated, time: .shortened)) 之前仍然有效，到时自动失效。")
        } else {
            note = nil
        }
    }
}

struct OkResponse: Codable { var ok: Bool? }

/// What `POST /v1/test-request` answers: the sample ask, and whether an identical one was already waiting.
struct TestRequestResult: Codable {
    var id: String
    var deduplicated: Bool?
}

enum Iso {
    private static let fractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    private static let plain = ISO8601DateFormatter()

    static func parse(_ s: String) -> Date? { fractional.date(from: s) ?? plain.date(from: s) }
}

/// What a human sees for each risk level.
enum Risk {
    static func label(_ risk: String) -> String {
        switch risk {
        case "high": return String(localized: "高风险")
        case "medium": return String(localized: "中风险")
        default: return String(localized: "低风险")
        }
    }
    static func symbol(_ risk: String) -> String {
        switch risk {
        case "high": return "exclamationmark.octagon.fill"
        case "medium": return "exclamationmark.triangle.fill"
        default: return "checkmark.shield.fill"
        }
    }
}
