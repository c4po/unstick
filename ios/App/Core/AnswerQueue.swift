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

/// Anything that can deliver an answer (the real client, or a stub in tests).
protocol AnswerSending {
    func answer(_ a: QueuedAnswer) async throws -> Ask
}

extension HubClient: AnswerSending {}

enum DeliveryResult: Equatable {
    case delivered(askId: String)
    /// The ask was already settled (answered on another device, expired, withdrawn): nothing left to do.
    case settled(askId: String, code: String)
    /// The hub refused the answer for good (bad nonce, unknown ask, credential revoked).
    case rejected(askId: String, code: String)
}

/// D11/D14: an answer is written to disk BEFORE anything is sent, then delivered with retries. The hub's state is the
/// only truth: an answer counts only once the hub has confirmed it, so a tap that never arrived is never silent.
actor AnswerQueue {
    static let maxAttempts = 30
    static let maxAge: TimeInterval = 3 * 3600   // asks live minutes to hours; an answer older than this is moot

    private let fileURL: URL
    private let now: () -> Date
    private var items: [QueuedAnswer]
    private var flushing = false

    init(fileURL: URL, now: @escaping () -> Date = Date.init) {
        self.fileURL = fileURL
        self.now = now
        if let data = try? Data(contentsOf: fileURL), let decoded = try? JSONDecoder().decode([QueuedAnswer].self, from: data) {
            items = decoded
        } else {
            items = []
        }
    }

    static func defaultURL() -> URL {
        let dir = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir.appendingPathComponent("answer-queue.json")
    }

    var count: Int { items.count }
    var pending: [QueuedAnswer] { items }

    @discardableResult
    func enqueue(askId: String, nonce: String, action: String, optionId: String?, text: String? = nil, via: String) -> QueuedAnswer {
        // Tapping twice must not queue twice.
        if let existing = items.first(where: { $0.askId == askId }) { return existing }
        let a = QueuedAnswer(askId: askId, nonce: nonce, action: action, optionId: optionId, text: text, via: via, idempotencyKey: UUID().uuidString, createdAt: now())
        items.append(a)
        persist()
        return a
    }

    /// Tries every queued answer once. Network trouble keeps an item for the next attempt; a definite answer from the hub
    /// (delivered, settled, rejected) removes it.
    func flush(using sender: AnswerSending) async -> [DeliveryResult] {
        guard !flushing else { return [] }
        flushing = true
        defer { flushing = false }
        var results: [DeliveryResult] = []
        for item in items {
            if now().timeIntervalSince(item.createdAt) > Self.maxAge || item.attempts >= Self.maxAttempts {
                remove(item)
                results.append(.settled(askId: item.askId, code: "abandoned"))
                continue
            }
            do {
                _ = try await sender.answer(item)
                remove(item)
                results.append(.delivered(askId: item.askId))
            } catch let e as HubError {
                if e.isSettled {
                    remove(item)
                    results.append(.settled(askId: item.askId, code: e.code))
                } else if e.status == 401 || e.status == 403 || e.status == 404 || e.status == 400 {
                    remove(item)
                    results.append(.rejected(askId: item.askId, code: e.code))
                } else {
                    bump(item)   // 429, 5xx: try again later
                }
            } catch {
                bump(item)       // offline, timeout: try again later
            }
        }
        return results
    }

    func clear() {
        items.removeAll()
        persist()
    }

    private func remove(_ item: QueuedAnswer) {
        items.removeAll { $0.idempotencyKey == item.idempotencyKey }
        persist()
    }

    private func bump(_ item: QueuedAnswer) {
        if let i = items.firstIndex(where: { $0.idempotencyKey == item.idempotencyKey }) {
            items[i].attempts += 1
            persist()
        }
    }

    private func persist() {
        if let data = try? JSONEncoder().encode(items) { try? data.write(to: fileURL, options: .atomic) }
    }
}
