import XCTest
@testable import Unstick

/// The rules for answering by voice (Siri on AirPods). The intents themselves cannot run here; these pin down what they are allowed to do.
final class VoicePolicyTests: XCTestCase {
    private let now = Date(timeIntervalSince1970: 1_800_000_000)

    private func ask(_ type: String = "approval", risk: String = "low", status: String = "pending", expiresIn: TimeInterval = 300, id: String = UUID().uuidString,
                     options: [AskOption]? = nil, multi: Bool? = nil) -> Ask {
        let expires = ISO8601DateFormatter().string(from: now.addingTimeInterval(expiresIn))
        return Ask(id: "ask_\(id)", type: type, status: status, statusReason: nil, version: 1, title: "t", body: nil, risk: risk, action: nil,
                   options: options, spec: multi.map { AskSpec(multi: $0) }, bindingCode: nil, origin: nil, createdAt: nil, expiresAt: expires, ttlRemainingSec: nil, nonce: "n", answer: nil)
    }

    private func outcome(_ c: VoiceCommand, _ asks: [Ask]) -> Result<Ask, VoiceRefusal> { VoicePolicy.target(for: c, in: asks, now: now) }

    func testApproveNeedsExactlyOneLowRiskApproval() {
        let one = ask()
        XCTAssertEqual(try? outcome(.approve, [one]).get(), one)
        XCTAssertEqual(outcome(.approve, []), .failure(.nothingPending))
        XCTAssertEqual(outcome(.approve, [ask(), ask()]), .failure(.several(2)), "two candidates: which one is meant is not guessable")
    }

    func testApproveNeverWorksAboveLowRisk() {
        XCTAssertEqual(outcome(.approve, [ask(risk: "medium")]), .failure(.needsPhone("risk")))
        XCTAssertEqual(outcome(.approve, [ask(risk: "high")]), .failure(.needsPhone("risk")))
    }

    func testDenyWorksForAnyRiskButStillNeedsToBeUnambiguous() {
        for risk in ["low", "medium", "high"] {
            let a = ask(risk: risk)
            XCTAssertEqual(try? outcome(.deny, [a]).get(), a, "denying is always safe (\(risk))")
        }
        XCTAssertEqual(outcome(.deny, [ask(), ask(risk: "high")]), .failure(.several(2)))
    }

    func testExpiredAndAnsweredRequestsDoNotCount() {
        let live = ask()
        XCTAssertEqual(try? outcome(.approve, [ask(expiresIn: -5), ask(status: "answered"), live, ask(status: "expired")]).get(), live)
        XCTAssertEqual(outcome(.approve, [ask(expiresIn: -5)]), .failure(.nothingPending))
    }

    func testAWaitingQuestionOfAnotherKindIsNeitherApprovedNorBlocking() {
        let text = ask("text")
        XCTAssertEqual(outcome(.approve, [text]), .failure(.otherKind("text")), "approve must never answer a text question")
        XCTAssertEqual(outcome(.deny, [text]), .failure(.otherKind("text")))
        let approval = ask()
        XCTAssertEqual(try? outcome(.approve, [text, approval]).get(), approval, "a text question elsewhere does not make approve ambiguous")
    }

    func testTextAnswersNeedOneQuestionAndNotHighRisk() {
        let t = ask("text")
        XCTAssertEqual(try? outcome(.text, [t]).get(), t)
        XCTAssertEqual(outcome(.text, [ask("text", risk: "high")]), .failure(.needsPhone("risk")))
        XCTAssertEqual(outcome(.text, [ask("text"), ask("text")]), .failure(.several(2)))
        XCTAssertEqual(outcome(.text, [ask()]), .failure(.otherKind("approval")))
    }

    func testChoiceNeedsALowRiskSingleSelectQuestion() {
        let opts = [AskOption(id: "a", label: "A"), AskOption(id: "b", label: "B")]
        let c = ask("choice", options: opts, multi: false)
        XCTAssertEqual(try? outcome(.choose, [c]).get(), c)
        XCTAssertEqual(outcome(.choose, [ask("choice", risk: "medium", options: opts)]), .failure(.needsPhone("risk")))
        XCTAssertEqual(outcome(.choose, [ask("choice", options: opts, multi: true)]), .failure(.needsPhone("multi")))
        XCTAssertEqual(outcome(.choose, [ask("choice", options: [opts[0]])]), .failure(.needsPhone("multi")))
    }

    // MARK: option matching

    private let options = [AskOption(id: "staging", label: "Staging"), AskOption(id: "prod", label: "Production"), AskOption(id: "dev", label: "开发环境")]

    func testSpokenOptionsMatchLabelsIdsAndOrdinals() {
        XCTAssertEqual(VoicePolicy.match(spoken: "Staging", in: options)?.id, "staging")
        XCTAssertEqual(VoicePolicy.match(spoken: " staging. ", in: options)?.id, "staging", "case, spaces and punctuation from dictation do not matter")
        XCTAssertEqual(VoicePolicy.match(spoken: "prod", in: options)?.id, "prod", "an id")
        XCTAssertEqual(VoicePolicy.match(spoken: "production", in: options)?.id, "prod")
        XCTAssertEqual(VoicePolicy.match(spoken: "选 staging 吧", in: options)?.id, "staging", "the label inside a sentence")
        XCTAssertEqual(VoicePolicy.match(spoken: "开发环境", in: options)?.id, "dev")
        XCTAssertEqual(VoicePolicy.match(spoken: "第二个", in: options)?.id, "prod")
        XCTAssertEqual(VoicePolicy.match(spoken: "third", in: options)?.id, "dev")
    }

    func testAnAmbiguousOrUnknownAnswerMatchesNothing() {
        XCTAssertNil(VoicePolicy.match(spoken: "", in: options))
        XCTAssertNil(VoicePolicy.match(spoken: "banana", in: options))
        XCTAssertNil(VoicePolicy.match(spoken: "第四个", in: options), "there is no fourth option")
        let twin = [AskOption(id: "a", label: "Deploy now"), AskOption(id: "b", label: "Deploy later")]
        XCTAssertNil(VoicePolicy.match(spoken: "deploy", in: twin), "two equally good matches: ask again instead of guessing")
        XCTAssertNil(VoicePolicy.match(spoken: "x", in: twin), "a single letter is not enough to match inside a label")
    }
}

final class VoiceSpeechTests: XCTestCase {
    private func ask(title: String = "npm test", risk: String = "low", key: String? = "deploy-bot") -> Ask {
        Ask(id: "ask_1", type: "approval", status: "pending", statusReason: nil, version: 1, title: title, body: nil, risk: risk, action: nil,
            options: nil, spec: nil, bindingCode: nil, origin: key.map { AskOrigin(keyName: $0, label: nil) }, createdAt: nil, expiresAt: "2027-01-01T00:00:00.000Z",
            ttlRemainingSec: nil, nonce: "n", answer: nil)
    }

    func testSummaryNamesWhoHowRiskyAndWhat() {
        XCTAssertEqual(VoiceSpeech.summary(ask(), language: "zh"), "来自deploy-bot。低风险：npm test")
        XCTAssertEqual(VoiceSpeech.summary(ask(risk: "medium"), language: "en"), "From deploy-bot. medium risk: npm test")
        XCTAssertEqual(VoiceSpeech.summary(ask(key: nil), language: "zh"), "低风险：npm test")
    }

    func testALongTitleIsClippedNotReadInFull() {
        let long = String(repeating: "很长的命令", count: 40)
        XCTAssertLessThan(VoiceSpeech.summary(ask(title: long), language: "zh").count, 100)
    }

    func testEveryRefusalHasASentenceInBothLanguages() {
        let all: [VoiceRefusal] = [.notConnected, .unreachable, .nothingPending, .several(3), .otherKind("text"), .otherKind("choice"), .otherKind("approval"), .needsPhone("risk"), .needsPhone("multi")]
        for r in all {
            for lang in ["zh", "en"] { XCTAssertFalse(VoiceSpeech.refusal(r, language: lang).isEmpty, "\(r) \(lang)") }
        }
        XCTAssertTrue(VoiceSpeech.refusal(.several(3), language: "zh").contains("3"))
        XCTAssertTrue(VoiceSpeech.refusal(.needsPhone("risk"), language: "zh").contains("手机"))
    }

    func testTheOutcomeIsHonestAboutWhatHappened() {
        XCTAssertEqual(VoiceSpeech.outcome(.delivered(askId: "a"), done: "已批准。", language: "zh"), "已批准。")
        XCTAssertTrue(VoiceSpeech.outcome(.settled(askId: "a", code: "x"), done: "已批准。", language: "zh").contains("处理过"))
        XCTAssertTrue(VoiceSpeech.outcome(.rejected(askId: "a", code: "x"), done: "已批准。", language: "zh").contains("拒绝了"))
        let queued = VoiceSpeech.outcome(nil, done: "已批准。", language: "zh")
        XCTAssertFalse(queued.contains("已批准"), "never say approved when it has only been queued")
        XCTAssertTrue(queued.contains("存好"))
    }

    func testReadingBackWhatWasHeardBeforeSendingText() {
        XCTAssertTrue(VoiceSpeech.confirmText("用 staging", language: "zh").contains("用 staging"))
        XCTAssertTrue(VoiceSpeech.confirmApprove(ask(), language: "en").hasPrefix("Approve this?"))
    }
}
