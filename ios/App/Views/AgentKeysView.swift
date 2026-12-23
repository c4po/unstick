import SwiftUI

/// The keys an account has handed to agents. A key can only ask/notify; it can never answer (that stays with the phone).
struct AgentKeysView: View {
    @EnvironmentObject var model: AppModel
    @State private var creating = false

    private var keys: [KeyInfo] { model.account?.keys ?? [] }

    var body: some View {
        List {
            if let e = model.accountError {
                Section { Label(e, systemImage: "exclamationmark.triangle").font(.footnote).foregroundStyle(.orange) }
            }
            Section {
                ForEach(keys) { k in
                    // View-based link on purpose: Settings reaches this screen with a view-based link, and mixing those with
                    // value-based links in one NavigationStack pushed this screen a second time on top of the detail.
                    NavigationLink { KeyDetailView(keyId: k.id) } label: { KeyRow(key: k) }
                }
                if keys.isEmpty && model.account != nil {
                    Text("还没有密钥。新建一个，交给你的 agent。").font(.footnote).foregroundStyle(.secondary)
                }
            } footer: {
                Text("每个 agent（或每台机器）用自己的密钥，丢了或泄露只撤销那一把。密钥只能提问和发通知，不能替你回答。")
            }
            Section {
                Button { creating = true } label: { Label("新建密钥", systemImage: "plus") }
            }
        }
        .navigationTitle("Agent 密钥")
        .navigationBarTitleDisplayMode(.inline)
        .refreshable { await model.refreshAccount() }
        .task { await model.refreshAccount() }
        .sheet(isPresented: $creating) { NewKeyView() }
    }
}

struct KeyRow: View {
    let key: KeyInfo

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack {
                Text(key.name).font(.headline)
                if key.paused { Text("已暂停").font(.caption2).padding(.horizontal, 6).padding(.vertical, 2).background(.orange.opacity(0.2), in: Capsule()) }
                if key.rotationEnds != nil { Text("轮换中").font(.caption2).padding(.horizontal, 6).padding(.vertical, 2).background(.blue.opacity(0.15), in: Capsule()) }
            }
            HStack(spacing: 6) {
                Text(key.scopeLabel)
                if let used = key.lastUsed { Text("· 最近使用 ") + Text(used, style: .relative) + Text("前") }
                else { Text("· 还没用过") }
            }
            .font(.caption)
            .foregroundStyle(.secondary)
        }
    }
}

struct KeyDetailView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    let keyId: String
    @State private var confirmRevoke = false
    @State private var confirmRotate = false

    private var key: KeyInfo? { model.account?.keys?.first { $0.id == keyId } }

    var body: some View {
        Form {
            if let key {
                if let e = model.accountError {
                    Section { Label(e, systemImage: "exclamationmark.triangle").font(.footnote).foregroundStyle(.orange) }
                }
                Section("信息") {
                    LabeledContent("名称", value: key.name)
                    LabeledContent("权限", value: key.scopeLabel)
                    LabeledContent("最近使用") {
                        if let used = key.lastUsed { Text(used, style: .relative) + Text("前") } else { Text("从未") }
                    }
                    if let ip = key.lastUsedIp { LabeledContent("最近来源", value: ip) }
                    if let rate = key.ratePerMin { LabeledContent("每分钟上限", value: "\(rate)") }
                    if let quota = key.dailyQuota { LabeledContent("每日上限", value: "\(quota)") }
                    if let end = key.rotationEnds {
                        LabeledContent("旧密钥有效至", value: end.formatted(date: .abbreviated, time: .shortened))
                    }
                }
                Section {
                    Toggle("暂停这把密钥", isOn: Binding(get: { key.paused }, set: { v in Task { await model.setKeyPaused(key, v) } }))
                } footer: {
                    Text("暂停时它的新请求会被拒绝，排队中的请求被取消，agent 回到本地确认。随时可以恢复。")
                }
                Section {
                    Button("轮换密钥…") { confirmRotate = true }
                } footer: {
                    Text("生成新密钥；旧密钥再用 24 小时，方便你更新 agent 的配置。")
                }
                Section {
                    Button("撤销密钥…", role: .destructive) { confirmRevoke = true }
                } footer: {
                    Text("立即失效，无法恢复；它排队中的请求会被取消。")
                }
            } else {
                Text("这把密钥已经不存在。").foregroundStyle(.secondary)
            }
        }
        .navigationTitle(key?.name ?? "密钥")
        .navigationBarTitleDisplayMode(.inline)
        .confirmationDialog("轮换后要在 agent 上换成新密钥，旧密钥 24 小时后失效。", isPresented: $confirmRotate, titleVisibility: .visible) {
            Button("轮换") { if let key { Task { await model.rotateKey(key) } } }
        }
        .confirmationDialog("撤销后这把密钥立刻不能用，无法恢复。", isPresented: $confirmRevoke, titleVisibility: .visible) {
            Button("撤销", role: .destructive) {
                if let key { Task { if await model.revokeKey(key) { dismiss() } } }
            }
        }
        .sheet(item: $model.issuedKey) { AgentSetupView(key: $0) }
    }
}

struct NewKeyView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var scope = "ask"
    @State private var created = false

    private var valid: Bool { !name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && name.count <= 64 }

    var body: some View {
        NavigationStack {
            Form {
                if let e = model.accountError {
                    Section { Label(e, systemImage: "exclamationmark.triangle").font(.footnote).foregroundStyle(.orange) }
                }
                Section {
                    TextField("例如 claude-code@my-mac", text: $name)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                } header: { Text("名称") } footer: {
                    Text("出现在每条请求上（「来自 …」），帮你认出是哪个 agent 在问。")
                }
                Section {
                    Picker("权限", selection: $scope) {
                        Text("可提问，也可发通知").tag("ask")
                        Text("只能发通知").tag("notify_only")
                    }
                    .pickerStyle(.inline)
                    .labelsHidden()
                } footer: {
                    Text("「只能发通知」适合 CI、定时任务：它发的内容永远不会要求你批准什么。")
                }
            }
            .navigationTitle("新建密钥")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("创建") { Task { created = await model.createKey(name: name, scope: scope) } }
                        .disabled(!valid || model.busy)
                }
            }
            .onAppear { model.accountError = nil }
            // The secret appears once, here; closing it closes this form too.
            .sheet(item: $model.issuedKey, onDismiss: { if created { dismiss() } }) { AgentSetupView(key: $0) }
        }
    }
}
