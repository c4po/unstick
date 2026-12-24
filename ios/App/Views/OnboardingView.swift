import SwiftUI

struct OnboardingView: View {
    @EnvironmentObject var model: AppModel
    @State private var mode = 0
    @State private var url = BuildConfig.defaultHubURL()
    @State private var inviteToken = ""
    @State private var credential = ""

    private var canSubmit: Bool {
        !model.busy && !url.trimmingCharacters(in: .whitespaces).isEmpty && (mode == 0 || !credential.trimmingCharacters(in: .whitespaces).isEmpty)
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    Text("把 AI agent 的确认请求推送到 iPhone、Apple Watch 和 AirPods，你点一下，agent 就继续。")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                }
                Section("服务器") {
                    TextField("服务器地址，例如 192.168.2.52:8080", text: $url)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }
                Section {
                    Picker("方式", selection: $mode) {
                        Text("创建账号").tag(0)
                        Text("连接已有账号").tag(1)
                    }
                    .pickerStyle(.segmented)
                    if mode == 0 {
                        TextField("邀请码（服务器要求时才需要）", text: $inviteToken)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                    } else {
                        SecureField("设备凭证（dvc_…）", text: $credential)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                    }
                }
                Section {
                    Button {
                        Task {
                            if mode == 0 { await model.createAccount(urlText: url, registerToken: inviteToken) }
                            else { await model.connect(urlText: url, credential: credential) }
                        }
                    } label: {
                        HStack {
                            Text(mode == 0 ? String(localized: "创建账号并开始") : String(localized: "连接"))
                            if model.busy { Spacer(); ProgressView() }
                        }
                    }
                    .disabled(!canSubmit)
                    if let e = model.error { Text(e).font(.footnote).foregroundStyle(.red) }
                } footer: {
                    Text(mode == 0 ? String(localized: "创建账号后，你会得到一组标识码和密钥，交给你的 AI agent 就能向你发送请求。密钥只显示一次。") : String(localized: "凭证只保存在这台设备的钥匙串里。"))
                }
            }
            .navigationTitle("欢迎使用 Unstick")
        }
    }
}
