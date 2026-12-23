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

struct MeResponse: Codable {
    var hubId: String
    var paused: Bool
    var away: Bool
}

struct OkResponse: Codable { var ok: Bool? }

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
        case "high": return "高风险"
        case "medium": return "中风险"
        default: return "低风险"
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
