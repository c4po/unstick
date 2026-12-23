import AppIntents
import Foundation

// "Hey Siri, …" through AirPods: read what is waiting, approve (low risk, after reading it back), deny, answer a text
// question, pick an option. The rules are in VoicePolicy; these are thin shells around it. Nothing here opens the app.

private func say(_ text: String) -> IntentDialog { IntentDialog(stringLiteral: text) }

@MainActor
private var language: String { NotificationRenderer.language() }

struct ReadRequestsIntent: AppIntent {
    static var title: LocalizedStringResource = "Read waiting requests"
    static var description = IntentDescription("Reads out what is waiting for your answer.")
    static var openAppWhenRun = false
    static var authenticationPolicy: IntentAuthenticationPolicy = .alwaysAllowed   // same bar as a low-risk notification button; the rules are in VoicePolicy

    @MainActor
    func perform() async throws -> some IntentResult & ProvidesDialog {
        let lang = language
        switch await AppModel.shared.voicePending() {
        case .failure(let r):
            return .result(dialog: say(VoiceSpeech.refusal(r, language: lang)))
        case .success(let all):
            let open = all.filter { $0.isPending && ($0.expiry.map { $0 > Date() } ?? true) }
                .sorted { ($0.createdAt ?? "") > ($1.createdAt ?? "") }
            guard let first = open.first else { return .result(dialog: say(VoiceSpeech.refusal(.nothingPending, language: lang))) }
            if open.count == 1 {
                return .result(dialog: say(VoiceSpeech.summary(first, language: lang) + (lang == "en" ? ". " : "。") + VoiceSpeech.howToAnswer(first, language: lang)))
            }
            let head = lang == "en" ? "\(open.count) requests are waiting. Latest: " : "有 \(open.count) 条请求在等你。最新一条："
            return .result(dialog: say(head + VoiceSpeech.summary(first, language: lang) + (lang == "en" ? ". Please look at your phone." : "。请在手机上处理。")))
        }
    }
}

struct ApproveRequestIntent: AppIntent {
    static var title: LocalizedStringResource = "Approve the waiting request"
    static var description = IntentDescription("Approves the single low-risk request that is waiting, after reading it back to you.")
    static var openAppWhenRun = false
    static var authenticationPolicy: IntentAuthenticationPolicy = .alwaysAllowed   // same bar as a low-risk notification button; the rules are in VoicePolicy

    @MainActor
    func perform() async throws -> some IntentResult & ProvidesDialog {
        let lang = language
        let model = AppModel.shared
        switch await model.voiceTarget(.approve) {
        case .failure(let r):
            return .result(dialog: say(VoiceSpeech.refusal(r, language: lang)))
        case .success(let ask):
            // The human cannot see the screen, so the only thing that makes "approve" an informed decision is hearing it first.
            do {
                try await requestConfirmation(result: .result(dialog: say(VoiceSpeech.confirmApprove(ask, language: lang))))
            } catch {
                return .result(dialog: say(lang == "en" ? "OK, not approved." : "好的，没有批准。"))
            }
            let result = await model.voiceAnswer(ask, action: "accept", optionId: "allow")
            return .result(dialog: say(VoiceSpeech.outcome(result, done: lang == "en" ? "Approved." : "已批准。", language: lang)))
        }
    }
}

struct DenyRequestIntent: AppIntent {
    static var title: LocalizedStringResource = "Deny the waiting request"
    static var description = IntentDescription("Denies the single approval request that is waiting. Denying is always safe, so it needs no confirmation.")
    static var openAppWhenRun = false
    static var authenticationPolicy: IntentAuthenticationPolicy = .alwaysAllowed   // same bar as a low-risk notification button; the rules are in VoicePolicy

    @MainActor
    func perform() async throws -> some IntentResult & ProvidesDialog {
        let lang = language
        let model = AppModel.shared
        switch await model.voiceTarget(.deny) {
        case .failure(let r):
            return .result(dialog: say(VoiceSpeech.refusal(r, language: lang)))
        case .success(let ask):
            let result = await model.voiceAnswer(ask, action: "decline", optionId: "deny")
            return .result(dialog: say(VoiceSpeech.outcome(result, done: lang == "en" ? "Denied." : "已拒绝。", language: lang)))
        }
    }
}

struct AnswerTextIntent: AppIntent {
    static var title: LocalizedStringResource = "Answer the waiting question"
    static var description = IntentDescription("Answers the single free-text question that is waiting with what you say.")
    static var openAppWhenRun = false
    static var authenticationPolicy: IntentAuthenticationPolicy = .alwaysAllowed   // same bar as a low-risk notification button; the rules are in VoicePolicy

    @Parameter(title: "Answer") var answer: String?

    @MainActor
    func perform() async throws -> some IntentResult & ProvidesDialog {
        let lang = language
        let model = AppModel.shared
        switch await model.voiceTarget(.text) {
        case .failure(let r):
            return .result(dialog: say(VoiceSpeech.refusal(r, language: lang)))
        case .success(let ask):
            guard let said = answer?.trimmingCharacters(in: .whitespacesAndNewlines), !said.isEmpty else {
                // Ask for the words only now that we know there is a question to answer.
                let prompt = (lang == "en" ? "\(NotificationRenderer.one(ask.title, 80)). What's your answer?" : "\(NotificationRenderer.one(ask.title, 80))。你的回答是？")
                throw $answer.needsValueError(say(prompt))
            }
            // Speech recognition makes mistakes and this goes to an agent as an instruction: read it back first.
            do {
                try await requestConfirmation(result: .result(dialog: say(VoiceSpeech.confirmText(said, language: lang))))
            } catch {
                return .result(dialog: say(lang == "en" ? "OK, not sent." : "好的，没有发送。"))
            }
            let result = await model.voiceAnswer(ask, action: "accept", optionId: nil, text: said)
            return .result(dialog: say(VoiceSpeech.outcome(result, done: lang == "en" ? "Sent." : "已发送。", language: lang)))
        }
    }
}

struct ChooseOptionIntent: AppIntent {
    static var title: LocalizedStringResource = "Choose an option"
    static var description = IntentDescription("Picks an option for the single low-risk multiple-choice question that is waiting.")
    static var openAppWhenRun = false
    static var authenticationPolicy: IntentAuthenticationPolicy = .alwaysAllowed   // same bar as a low-risk notification button; the rules are in VoicePolicy

    @Parameter(title: "Option") var option: String?

    @MainActor
    func perform() async throws -> some IntentResult & ProvidesDialog {
        let lang = language
        let model = AppModel.shared
        switch await model.voiceTarget(.choose) {
        case .failure(let r):
            return .result(dialog: say(VoiceSpeech.refusal(r, language: lang)))
        case .success(let ask):
            let options = ask.options ?? []
            let list = VoiceSpeech.optionList(options, language: lang)
            guard let said = option, !said.isEmpty else {
                throw $option.needsValueError(say((lang == "en" ? "\(NotificationRenderer.one(ask.title, 80)). Options: \(list). Which one?" : "\(NotificationRenderer.one(ask.title, 80))。选项有：\(list)。选哪个？")))
            }
            guard let chosen = VoicePolicy.match(spoken: said, in: options) else {
                throw $option.needsValueError(say(lang == "en" ? "I didn't catch that. Options: \(list)." : "没听清。选项有：\(list)。"))
            }
            let result = await model.voiceAnswer(ask, action: "accept", optionId: chosen.id)
            let done = lang == "en" ? "Chose \(NotificationRenderer.one(chosen.label, 30))." : "已选择\(NotificationRenderer.one(chosen.label, 30))。"
            return .result(dialog: say(VoiceSpeech.outcome(result, done: done, language: lang)))
        }
    }
}

/// Phrases are registered in English here; Chinese ones live in zh-Hans.lproj/AppShortcuts.strings. Each must contain the app name.
struct UnstickShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(intent: ReadRequestsIntent(), phrases: ["What is waiting in \(.applicationName)", "Check \(.applicationName)"], shortTitle: "Waiting requests", systemImageName: "tray.full")
        AppShortcut(intent: ApproveRequestIntent(), phrases: ["Approve \(.applicationName)", "Approve in \(.applicationName)", "Approve it in \(.applicationName)"], shortTitle: "Approve", systemImageName: "checkmark.circle")
        AppShortcut(intent: DenyRequestIntent(), phrases: ["Deny \(.applicationName)", "Deny in \(.applicationName)", "Deny it in \(.applicationName)"], shortTitle: "Deny", systemImageName: "xmark.circle")
        AppShortcut(intent: AnswerTextIntent(), phrases: ["Answer \(.applicationName)", "Answer in \(.applicationName)", "Reply in \(.applicationName)"], shortTitle: "Answer", systemImageName: "mic.circle")
        AppShortcut(intent: ChooseOptionIntent(), phrases: ["Choose \(.applicationName)", "Choose in \(.applicationName)", "Pick in \(.applicationName)"], shortTitle: "Choose", systemImageName: "list.bullet.circle")
    }
}
