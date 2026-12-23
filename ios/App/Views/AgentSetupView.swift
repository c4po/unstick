import SwiftUI

/// Shown once, right after the account is created: the agent key cannot be shown again.
struct AgentSetupView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    let account: RegisterResponse
    @State private var copied = false

    private var snippet: String {
        let url = model.hubURL?.absoluteString ?? ""
        return """
        {
          "url": "\(url)",
          "hub_id": "\(account.hubId)",
          "key": "\(account.agentKey.secret)",
          "agent": "claude-code@my-mac",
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
                }
                Section("标识码") { Text(account.hubId).font(.system(.title3, design: .monospaced)).textSelection(.enabled) }
                Section("Agent 密钥") { Text(account.agentKey.secret).font(.system(.footnote, design: .monospaced)).textSelection(.enabled) }
                Section {
                    Button {
                        UIPasteboard.general.string = snippet
                        copied = true
                    } label: {
                        Label(copied ? "已复制配置" : "复制 agent 配置（JSON）", systemImage: copied ? "checkmark" : "doc.on.doc")
                    }
                } footer: {
                    Text("通用剪贴板会把它同步到你的 Mac。")
                }
                Section {
                    Button("我已保存，继续") { dismiss() }.bold()
                }
            }
            .navigationTitle("交给你的 agent")
        }
    }
}
