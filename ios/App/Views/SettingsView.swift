import SwiftUI

struct SettingsView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var report: [String] = []
    @State private var checking = false
    @State private var confirmDisconnect = false

    var body: some View {
        NavigationStack {
            Form {
                Section("账号") {
                    LabeledContent("服务器", value: model.hubURL?.absoluteString ?? "—")
                    LabeledContent("标识码", value: model.hubId ?? "—")
                }
                Section("通知") {
                    LabeledContent("权限", value: model.notificationStatus.label)
                    LabeledContent("推送 token", value: model.apnsToken.map { String($0.prefix(8)) + "…" } ?? "未获取")
                    LabeledContent("登记到服务器", value: model.tokenRegistered ? "是" : "否")
                    if model.notificationStatus == .denied {
                        Button("打开系统设置") {
                            if let u = URL(string: UIApplication.openSettingsURLString) { UIApplication.shared.open(u) }
                        }
                    } else if model.notificationStatus == .notDetermined {
                        Button("允许通知") { Task { _ = await NotificationCoordinator.shared.requestAuthorization(); await model.refreshNotificationStatus() } }
                    }
                }
                Section("诊断") {
                    Button {
                        Task { checking = true; report = await model.diagnose(); checking = false }
                    } label: {
                        HStack { Text("检查连接"); if checking { Spacer(); ProgressView() } }
                    }
                    ForEach(report, id: \.self) { Text($0).font(.footnote) }
                }
                Section {
                    Button("断开连接", role: .destructive) { confirmDisconnect = true }
                } footer: {
                    Text("只清除这台设备上的凭证；账号和 agent 密钥仍在服务器上。")
                }
            }
            .navigationTitle("设置")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } } }
            .confirmationDialog("断开后这台设备不再收到请求，也无法回答。", isPresented: $confirmDisconnect, titleVisibility: .visible) {
                Button("断开连接", role: .destructive) { Task { await model.disconnect(); dismiss() } }
            }
        }
    }
}
