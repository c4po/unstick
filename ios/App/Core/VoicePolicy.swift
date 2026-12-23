import Foundation

/// What a spoken command is allowed to do (DESIGN 5.4). Pure, so the safety rules are unit-tested instead of hoped for.
///
/// - **Approve** only when exactly one approval is waiting AND it is low risk. Anything above low risk needs the phone
///   (unlock / Face ID), the same bar as the notification buttons.
/// - **Deny** is always safe, so it works for any risk, but still only when it is unambiguous which request is meant.
/// - **Text / choice** answers only when exactly one question of that kind is waiting and it is low enough risk to answer
///   from a notification.
/// "Exactly one" is counted among requests of the kind the command can apply to, so a waiting text question never blocks
/// "approve" and never gets approved by it.
enum VoiceCommand: Equatable {
    case approve, deny, text, choose

    var askType: String {
        switch self {
        case .approve, .deny: return "approval"
        case .text: return "text"
        case .choose: return "choice"
        }
    }
}

enum VoiceRefusal: Error, Equatable {
    case notConnected
    case unreachable
    case nothingPending
    case several(Int)               // more than one candidate: which one is meant is not guessable
    case otherKind(String)          // something is waiting, but not of the kind this command answers
    case needsPhone(String)         // "risk" | "multi": too serious or too complex for a voice answer
}

enum VoicePolicy {
    static func target(for command: VoiceCommand, in asks: [Ask], now: Date = Date()) -> Result<Ask, VoiceRefusal> {
        let open = asks.filter { $0.isPending && ($0.expiry.map { $0 > now } ?? true) }
        let mine = open.filter { $0.type == command.askType }
        if mine.isEmpty { return .failure(open.first.map { .otherKind($0.type) } ?? .nothingPending) }
        if mine.count > 1 { return .failure(.several(mine.count)) }
        let ask = mine[0]
        switch command {
        case .approve:
            if ask.risk != "low" { return .failure(.needsPhone("risk")) }
        case .deny:
            break
        case .text:
            if ask.risk == "high" { return .failure(.needsPhone("risk")) }
        case .choose:
            if ask.risk != "low" { return .failure(.needsPhone("risk")) }
            if ask.spec?.multi == true || (ask.options ?? []).count < 2 { return .failure(.needsPhone("multi")) }
        }
        return .success(ask)
    }

    // MARK: matching what was said to an option

    private static let ordinals: [(words: [String], index: Int)] = [
        (["第一个", "第一", "一", "1", "first", "one"], 0),
        (["第二个", "第二", "二", "2", "second", "two"], 1),
        (["第三个", "第三", "三", "3", "third", "three"], 2),
        (["第四个", "第四", "四", "4", "fourth", "four"], 3),
    ]

    static func normalise(_ s: String) -> String {
        s.lowercased().unicodeScalars.filter { !CharacterSet.punctuationCharacters.union(.whitespacesAndNewlines).union(.symbols).contains($0) }.map(String.init).joined()
    }

    /// The option the human meant, or nil when it is not clear (no match, or several equally good matches).
    static func match(spoken: String, in options: [AskOption]) -> AskOption? {
        let said = normalise(spoken)
        guard !said.isEmpty, !options.isEmpty else { return nil }
        let exact = options.filter { normalise($0.label) == said || normalise($0.id) == said }
        if exact.count == 1 { return exact[0] }
        if exact.count > 1 { return nil }
        for o in ordinals where o.words.contains(said) { return o.index < options.count ? options[o.index] : nil }
        // "选 staging 吧" contains the label, or the label contains what was said ("prod" → "Production")
        let loose = options.filter {
            let l = normalise($0.label), i = normalise($0.id)
            return (!l.isEmpty && said.contains(l)) || (!i.isEmpty && said.contains(i)) || (said.count >= 2 && l.contains(said))
        }
        return loose.count == 1 ? loose[0] : nil
    }
}

/// The sentences Siri says. Short on purpose: they are heard through earbuds, one at a time.
enum VoiceSpeech {
    private static func risk(_ r: String, _ en: Bool) -> String {
        switch r {
        case "high": return en ? "high risk" : "高风险"
        case "medium": return en ? "medium risk" : "中风险"
        default: return en ? "low risk" : "低风险"
        }
    }

    /// One line about a request: who, how risky, what. The command text is clipped, never read in full.
    static func summary(_ ask: Ask, language: String) -> String {
        let en = language == "en"
        let who = ask.origin?.keyName.map { NotificationRenderer.one($0, 24) } ?? ""
        let what = NotificationRenderer.one(ask.title, 60)
        let from = who.isEmpty ? "" : (en ? "From \(who). " : "来自\(who)。")
        return from + risk(ask.risk, en) + (en ? ": " : "：") + what
    }

    static func confirmApprove(_ ask: Ask, language: String) -> String {
        language == "en" ? "Approve this? \(summary(ask, language: language))" : "要批准吗？\(summary(ask, language: language))"
    }

    static func confirmText(_ text: String, language: String) -> String {
        language == "en" ? "You said: \(NotificationRenderer.one(text, 200)). Send it?" : "你说的是：\(NotificationRenderer.one(text, 200))。发送吗？"
    }

    static func optionList(_ options: [AskOption], language: String) -> String {
        options.map { NotificationRenderer.one($0.label, 30) }.joined(separator: language == "en" ? ", " : "、")
    }

    static func refusal(_ r: VoiceRefusal, language: String) -> String {
        let en = language == "en"
        switch r {
        case .notConnected: return en ? "Unstick is not connected to a server yet. Open the app first." : "Unstick 还没有连接服务器，请先打开 App。"
        case .unreachable: return en ? "I couldn't reach the server." : "连不上服务器。"
        case .nothingPending: return en ? "Nothing is waiting for you." : "现在没有待处理的请求。"
        case .several(let n): return en ? "\(n) requests are waiting. Please look at your phone." : "有 \(n) 条请求在等你，请在手机上查看。"
        case .otherKind(let type):
            let kind = type == "text" ? (en ? "a text question" : "一个文字问题") : type == "choice" ? (en ? "a multiple-choice question" : "一个选择题") : (en ? "an approval" : "一个批准请求")
            return en ? "What's waiting is \(kind), which that command doesn't answer." : "现在等你的是\(kind)，这个说法回答不了它。"
        case .needsPhone(let why):
            if why == "multi" { return en ? "That one needs the phone to answer." : "这条要在手机上回答。" }
            return en ? "That request is above low risk. Please check your phone." : "这条风险较高，请在手机上确认。"
        }
    }

    static func outcome(_ result: DeliveryResult?, done: String, language: String) -> String {
        let en = language == "en"
        switch result {
        case .delivered: return done
        case .settled: return en ? "That request was already handled." : "这条请求已经被处理过了。"
        case .rejected: return en ? "The server refused the answer. Open the app to check." : "服务器拒绝了这个回答，请打开 App 看看。"
        case .none: return en ? "Couldn't send it just now. It is saved and will go out when the connection is back." : "暂时没发出去，已经存好，网络恢复后自动发送。"
        }
    }

    /// What Siri offers after reading a request out, so the next thing to say is obvious.
    static func howToAnswer(_ ask: Ask, language: String) -> String {
        let en = language == "en"
        switch ask.type {
        case "approval": return ask.risk == "low" ? (en ? "Say approve or deny." : "你可以说批准，或者拒绝。") : (en ? "You can say deny, or open the phone to approve." : "你可以说拒绝，批准要在手机上。")
        case "text": return en ? "Say answer, then what you want to reply." : "说「回答」，然后说出你的回复。"
        case "choice": return en ? "Options: \(optionList(ask.options ?? [], language: language))." : "选项有：\(optionList(ask.options ?? [], language: language))。"
        default: return ""
        }
    }
}
