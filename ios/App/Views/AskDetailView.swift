import SwiftUI

struct AskDetailView: View {
    @EnvironmentObject var model: AppModel
    let askId: String
    @State private var sending = false
    @State private var outcome: String?
    @State private var text = ""

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                if let ask = model.ask(askId) { content(ask) } else { ProgressView().frame(maxWidth: .infinity) }
            }
            .padding()
        }
        .navigationTitle("请求")
        .navigationBarTitleDisplayMode(.inline)
        .task {
            await model.load(askId)
            await model.sendReceipt(askId, kind: "seen")
        }
    }

    @ViewBuilder
    private func content(_ ask: Ask) -> some View {
        HStack(spacing: 8) {
            Image(systemName: Risk.symbol(ask.risk)).foregroundStyle(Palette.risk(ask.risk))
            Text(Risk.label(ask.risk)).bold().foregroundStyle(Palette.risk(ask.risk))
            Spacer()
            if let code = ask.bindingCode {
                Text("核对码 \(code)").font(.system(.footnote, design: .monospaced)).padding(.horizontal, 8).padding(.vertical, 3).background(.quaternary, in: Capsule())
            }
        }
        Text(ask.title).font(.title2.bold())
        if let body = ask.body, !body.isEmpty { Text(body) }
        if let a = ask.action {
            VStack(alignment: .leading, spacing: 6) {
                if let tool = a.tool { Text(tool).font(.caption).foregroundStyle(.secondary) }
                if !a.headline.isEmpty {
                    Text(a.headline)
                        .font(.system(.callout, design: .monospaced))
                        .textSelection(.enabled)
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
                }
                if let cwd = a.cwd { Label(cwd, systemImage: "folder").font(.caption).foregroundStyle(.secondary) }
            }
        }
        // built here, not taken from the hub's `origin.label`, which the hub writes in its own language
        Text(ask.origin?.keyName.map { String(localized: "由「\($0)」自述") } ?? String(localized: "由 agent 自述")).font(.footnote).foregroundStyle(.secondary)

        if ask.isPending, let exp = ask.expiry {
            Label { Text("剩余 ") + Text(exp, style: .timer) } icon: { Image(systemName: "clock") }
                .font(.footnote)
                .foregroundStyle(.secondary)
        }
        Divider()
        if ask.isPending { controls(ask) } else { settled(ask) }
        if let outcome { Text(outcome).font(.footnote).foregroundStyle(.secondary) }
    }

    @ViewBuilder
    private func controls(_ ask: Ask) -> some View {
        let allow = ask.options?.first { $0.effect == "allow" }
        let deny = ask.options?.first { $0.effect == "deny" }
        switch ask.type {
        case "approval":
            VStack(spacing: 10) {
                Button {
                    Task { await send(ask, action: "accept", optionId: allow?.id ?? "allow") }
                } label: {
                    Label(ask.isHighRisk ? String(localized: "批准（需要 Face ID）") : String(localized: "批准"), systemImage: "checkmark").frame(maxWidth: .infinity)
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
                Button(role: .destructive) {
                    Task { await send(ask, action: "decline", optionId: deny?.id ?? "deny") }
                } label: {
                    Label("拒绝", systemImage: "xmark").frame(maxWidth: .infinity)
                }
                .buttonStyle(.bordered)
                .controlSize(.large)
            }
            .disabled(sending)
        case "choice" where ask.spec?.multi != true:
            VStack(spacing: 10) {
                ForEach(ask.options ?? []) { o in
                    Button { Task { await send(ask, action: "accept", optionId: o.id) } } label: { Text(o.label).frame(maxWidth: .infinity) }
                        .buttonStyle(.bordered)
                        .controlSize(.large)
                }
            }
            .disabled(sending)
        case "text":
            VStack(spacing: 10) {
                TextField(ask.spec?.text?.placeholder ?? String(localized: "你的回答"), text: $text, axis: .vertical)
                    .textFieldStyle(.roundedBorder)
                    .lineLimit(1...6)
                Button { Task { await send(ask, action: "accept", optionId: nil, text: text) } } label: { Text("发送").frame(maxWidth: .infinity) }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
                    .disabled(sending || text.isEmpty)
            }
        default:
            Text("这类问题（多选）下一版再支持，先在电脑上回答。").font(.footnote).foregroundStyle(.secondary)
        }
        Button("稍后再说") { Task { await send(ask, action: "defer", optionId: nil) } }
            .font(.footnote)
            .disabled(sending)
    }

    @ViewBuilder
    private func settled(_ ask: Ask) -> some View {
        let (icon, line) = Self.settledLine(ask)
        Label(line, systemImage: icon).font(.headline)
    }

    static func settledLine(_ ask: Ask) -> (String, String) {
        switch ask.status {
        case "answered":
            switch ask.answer?.action {
            case "accept": return ("checkmark.circle.fill", ask.isApproval ? String(localized: "已批准") : String(localized: "已回答"))
            case "decline": return ("xmark.circle.fill", String(localized: "已拒绝"))
            default: return ("clock.arrow.circlepath", String(localized: "已稍后处理"))
            }
        case "expired": return ("clock.badge.exclamationmark", String(localized: "已过期，agent 已回到本地提示"))
        case "cancelled":
            return ("arrow.uturn.backward.circle", ask.statusReason == "answered_locally" ? String(localized: "已在电脑上处理") : String(localized: "已撤回"))
        case "superseded": return ("arrow.triangle.2.circlepath", String(localized: "已被新请求替换"))
        default: return ("questionmark.circle", ask.status)
        }
    }

    private func send(_ ask: Ask, action: String, optionId: String?, text: String? = nil) async {
        guard let nonce = ask.nonce else { outcome = String(localized: "缺少一次性码，请下拉刷新后再试"); return }
        sending = true
        outcome = nil
        defer { sending = false }
        if ask.isHighRisk && action == "accept" {
            guard await Biometric.authenticate(reason: String(localized: "批准高风险操作：\(ask.title)")) else { outcome = String(localized: "没有通过验证，已取消"); return }
        }
        let results = await model.submit(askId: ask.id, nonce: nonce, action: action, optionId: optionId, text: text, via: "app")
        if let first = results.first {
            switch first {
            case .delivered: outcome = nil
            case .settled(_, let code): outcome = String(localized: "这个请求已经被处理过了（\(code)）")
            case .rejected(_, let code): outcome = String(localized: "服务器没有接受这次回答（\(code)）")
            }
        } else {
            outcome = model.queueCount > 0 ? String(localized: "没有连上服务器，答案已保存，联网后会自动发送") : nil
        }
    }
}
