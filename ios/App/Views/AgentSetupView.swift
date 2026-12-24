import SwiftUI

/// A secret the hub will never show again: right after sign-up, after creating a key, after rotating one.
struct AgentSetupView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    let key: IssuedKey
    @State private var copied = false

    private var snippet: String {
        let url = model.hubURL?.absoluteString ?? ""
        return """
        {
          "url": "\(url)",
          "hub_id": "\(key.hubId)",
          "key": "\(key.secret)",
          "agent": "\(key.agentLabel)",
          "ttl": 300
        }
        """
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    Text("这是给你的 AI agent 用的标识码和密钥。**密钥只显示这一次**，请现在复制，放进 agent 所在机器的 `~/.config/approval-hub/config.json`。")
                        .font(.subheadline)
                    if let note = key.note { Label(note, systemImage: "clock.arrow.circlepath").font(.footnote) }
                }
                Section("标识码") { Text(key.hubId).font(.system(.title3, design: .monospaced)).textSelection(.enabled) }
                Section("密钥「\(key.name)」") { Text(key.secret).font(.system(.footnote, design: .monospaced)).textSelection(.enabled) }
                Section {
                    Button {
                        UIPasteboard.general.string = snippet
                        copied = true
                    } label: {
                        Label(copied ? String(localized: "已复制配置") : String(localized: "复制 agent 配置（JSON）"), systemImage: copied ? "checkmark" : "doc.on.doc")
                    }
                } footer: {
                    Text("通用剪贴板会把它同步到你的 Mac。")
                }
                Section {
                    Button("我已保存，继续") { dismiss() }.bold()
                }
            }
            .navigationTitle("交给你的 agent")
            .navigationBarTitleDisplayMode(.inline)
            .interactiveDismissDisabled()
        }
    }
}
