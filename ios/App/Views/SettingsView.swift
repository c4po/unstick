import SwiftUI

struct SettingsView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var report: [String] = []
    @State private var checking = false
    @State private var confirmDisconnect = false
    @State private var deviceToRemove: DeviceInfo?

    private var account: MeResponse? { model.account }

    var body: some View {
        NavigationStack {
            Form {
                if let e = model.accountError {
                    Section { Label(e, systemImage: "exclamationmark.triangle").font(.footnote).foregroundStyle(.orange) }
                }
                Section("账号") {
                    LabeledContent("服务器", value: model.hubURL?.absoluteString ?? "—")
                    LabeledContent("标识码", value: model.hubId ?? "—")
                    NavigationLink {
                        AgentKeysView()
                    } label: {
                        LabeledContent("Agent 密钥", value: account?.keys.map { String(localized: "\($0.count) 把") } ?? "")
                    }
                }
                controls
                tryIt
                airpods
                devices
                Section("通知") {
                    LabeledContent("权限", value: model.notificationStatus.label)
                    LabeledContent("推送 token", value: model.apnsToken.map { String($0.prefix(8)) + "…" } ?? String(localized: "未获取"))
                    LabeledContent("登记到服务器", value: model.tokenRegistered ? String(localized: "是") : String(localized: "否"))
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
                    NavigationLink("删除账号…") { DeleteAccountView() }.foregroundStyle(.red)
                } footer: {
                    Text("「断开连接」只清除这台设备上的凭证，账号和 agent 密钥仍在服务器上；「删除账号」会删掉服务器上的一切。")
                }
            }
            .navigationTitle("设置")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } } }
            .task { await model.refreshAccount() }
            .refreshable { await model.refreshAccount() }
            .confirmationDialog("断开后这台设备不再收到请求，也无法回答。", isPresented: $confirmDisconnect, titleVisibility: .visible) {
                Button("断开连接", role: .destructive) { Task { await model.disconnect(); dismiss() } }
            }
            .confirmationDialog(
                deviceToRemove.map { String(localized: "移除「\($0.name ?? String(localized: "未命名设备"))」？它将不再收到请求。") } ?? "",
                isPresented: Binding(get: { deviceToRemove != nil }, set: { if !$0 { deviceToRemove = nil } }),
                titleVisibility: .visible,
                presenting: deviceToRemove
            ) { d in
                Button("移除", role: .destructive) { Task { await model.removeDevice(d) } }
            }
        }
    }

    // MARK: pause and away

    @ViewBuilder private var controls: some View {
        Section {
            Toggle("暂停所有请求", isOn: Binding(
                get: { account?.paused ?? false },
                set: { v in Task { await model.setAccountPaused(v) } }
            ))
            .disabled(account == nil || model.busy)
            if account?.away == true {
                LabeledContent("离开模式") {
                    if let end = account?.awayEnd { Text("到 \(end.formatted(date: .omitted, time: .shortened))") } else { Text("已开启") }
                }
                Button("关闭离开模式") { Task { await model.setAway(false) } }
            } else {
                Menu("开启离开模式") {
                    Button("4 小时") { Task { await model.setAway(true, hours: 4) } }
                    Button("8 小时") { Task { await model.setAway(true, hours: 8) } }
                    Button("24 小时") { Task { await model.setAway(true, hours: 24) } }
                    Button("直到我关闭") { Task { await model.setAway(true) } }
                }
                .disabled(account == nil || model.busy)
            }
        } header: { Text("开关") } footer: {
            Text("暂停：agent 的新请求不再推送给你，回到各自的本地确认。离开模式：请求不再等 30 秒宽限期，立刻推送到手机。")
        }
    }

    // MARK: AirPods

    /// Samples that arrive like a real request, so the notification, the Watch and the answer flow can be tried without an agent.
    @ViewBuilder private var tryIt: some View {
        Section {
            Button("发一条批准请求") { Task { await model.sendTestRequest("approval") } }
                .accessibilityIdentifier("test-approval")
            Button("发一条选择题") { Task { await model.sendTestRequest("choice") } }
                .accessibilityIdentifier("test-choice")
            Button("发一条文字回答题") { Task { await model.sendTestRequest("text") } }
                .accessibilityIdentifier("test-text")
            if let note = model.testRequestNote { Text(note).font(.footnote).foregroundStyle(.secondary) }
        } header: {
            Text("试一试")
        } footer: {
            Text("示例请求和真实请求一样会推送到手机和 Apple Watch，发送者显示为「Unstick test」。回答只会被记录，不会执行任何操作。")
        }
        .disabled(model.busy)
    }

    @ViewBuilder private var airpods: some View {
        Section {
            Toggle("让 Siri 朗读每条请求", isOn: Binding(
                get: { account?.announce ?? false },
                set: { v in Task { await model.setAnnounce(v) } }
            ))
            .disabled(account == nil || account?.announce == nil || model.busy)
            Button("打开 Unstick 的系统通知设置") {
                if let u = URL(string: UIApplication.openSettingsURLString) { UIApplication.shared.open(u) }
            }
        } header: { Text("AirPods 朗读") } footer: {
            Text("""
            戴着 AirPods、手机锁屏时，Siri 会把通知念给你听，但只念「时效性」通知和你在系统里点名允许的 App。
            • 打开上面的开关：你能回答的请求（批准、选择、文字）都会变成时效性通知，Siri 直接朗读；代价是它们也会穿透专注模式/勿扰。
            • 或在 iPhone「设置 → 通知 → 朗读通知」里打开 Unstick。（系统不允许 App 直接跳到那一页，只能手动进入。）
            开关需要服务器支持，旧服务器上是灰的。
            """)
        }
    }

    // MARK: devices

    @ViewBuilder private var devices: some View {
        if let list = account?.devices, !list.isEmpty {
            Section {
                ForEach(list) { d in
                    VStack(alignment: .leading, spacing: 2) {
                        HStack {
                            Text(d.name ?? String(localized: "未命名设备"))
                            if d.isCurrent { Text("这台").font(.caption2).padding(.horizontal, 6).padding(.vertical, 2).background(.blue.opacity(0.15), in: Capsule()) }
                        }
                        HStack(spacing: 6) {
                            Text(d.reachable ? String(localized: "可接收推送") : String(localized: "收不到推送"))
                            if let seen = d.lastSeen { Text("· 最近活动 ") + Text(seen, style: .relative) + Text("前") }
                        }
                        .font(.caption)
                        .foregroundStyle(d.reachable ? Color.secondary : Color.orange)
                    }
                    .swipeActions(edge: .trailing) {
                        if !d.isCurrent && list.count > 1 {
                            Button("移除", role: .destructive) { deviceToRemove = d }
                        }
                    }
                }
            } header: { Text("设备") } footer: {
                Text(list.count > 1 ? String(localized: "左滑移除其它设备；这台设备要用「断开连接」。") : "")
            }
        }
    }
}
