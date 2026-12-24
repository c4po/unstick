import SwiftUI

/// Account deletion is irreversible, so the hub id has to be typed.
struct DeleteAccountView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var typed = ""

    static func normalize(_ s: String) -> String {
        s.uppercased().filter { $0.isLetter || $0.isNumber }
    }

    private var matches: Bool {
        guard let id = model.hubId else { return false }
        return !typed.isEmpty && Self.normalize(typed) == Self.normalize(id)
    }

    var body: some View {
        Form {
            Section {
                Text("会删除服务器上的这个账号：**所有 agent 密钥、设备、待处理请求和审计记录**，无法恢复。正在等待回答的 agent 会收到错误并回到本地确认。")
                    .font(.subheadline)
            }
            if let e = model.accountError {
                Section { Label(e, systemImage: "exclamationmark.triangle").font(.footnote).foregroundStyle(.orange) }
            }
            Section {
                TextField(model.hubId ?? String(localized: "标识码"), text: $typed)
                    .textInputAutocapitalization(.characters)
                    .autocorrectionDisabled()
                    .font(.system(.body, design: .monospaced))
            } header: { Text("输入标识码确认") } footer: {
                Text("标识码：\(model.hubId ?? "—")")
            }
            Section {
                Button("永久删除账号", role: .destructive) { Task { if await model.deleteAccount() { dismiss() } } }
                    .disabled(!matches || model.busy)
            }
        }
        .navigationTitle("删除账号")
        .navigationBarTitleDisplayMode(.inline)
        .onAppear { model.accountError = nil }
    }
}
