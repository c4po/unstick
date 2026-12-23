import Foundation

/// One answer the human has given that the hub has not confirmed yet.
struct QueuedAnswer: Codable, Equatable, Identifiable {
    var askId: String
    var nonce: String
    var action: String          // accept | decline | defer
    var optionId: String?
    var text: String?
    var via: String             // notification | app
    var idempotencyKey: String
    var createdAt: Date
    var attempts: Int = 0

    var id: String { idempotencyKey }
}
