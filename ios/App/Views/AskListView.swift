import SwiftUI

struct AskListView: View {
    @EnvironmentObject var model: AppModel

    var body: some View {
        NavigationStack(path: $model.navPath) {
            List {
                if let e = model.error {
                    Section { Label(e, systemImage: "exclamationmark.triangle").font(.footnote).foregroundStyle(.orange) }
                }
                if model.notificationStatus == .denied {
                    Section { Label("通知被关闭了：到「设置 → 通知 → Unstick」打开，否则收不到请求。", systemImage: "bell.slash").font(.footnote).foregroundStyle(.orange) }
                }
                if model.queueCount > 0 {
                    Section { Label("有 \(model.queueCount) 个答案还没送达，网络恢复后会自动重发。", systemImage: "arrow.triangle.2.circlepath").font(.footnote) }
                }
                if model.asks.isEmpty {
                    Section {
                        ContentUnavailableView {
                            Label("没有待处理的请求", systemImage: "checkmark.circle")
                        } description: {
                            Text("agent 需要你确认时，会推送到这里和你的 Apple Watch。想先试试？发一条示例请求给自己，不会执行任何操作。")
                        } actions: {
                            Button("发一条测试请求") { Task { await model.sendTestRequest("approval") } }
                                .buttonStyle(.borderedProminent)
                                .disabled(model.busy)
                                .accessibilityIdentifier("send-test-request")
                            if let note = model.testRequestNote { Text(note).font(.footnote).foregroundStyle(.secondary) }
                        }
                        .listRowBackground(Color.clear)
                    }
                } else {
                    Section("待处理") {
                        ForEach(model.asks) { ask in
                            NavigationLink(value: ask.id) { AskRow(ask: ask) }
                        }
                    }
                }
            }
            .navigationTitle("Unstick")
            .navigationDestination(for: String.self) { id in AskDetailView(askId: id) }
            .refreshable { await model.sync() }
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button { model.showSettings = true } label: { Image(systemName: "gearshape") }.accessibilityIdentifier("open-settings")
                }
            }
            .sheet(isPresented: $model.showSettings) { SettingsView() }
        }
    }
}

struct AskRow: View {
    let ask: Ask

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: Risk.symbol(ask.risk))
                .foregroundStyle(Palette.risk(ask.risk))
                .font(.title3)
            VStack(alignment: .leading, spacing: 3) {
                Text(ask.title).font(.headline).lineLimit(2)
                if let line = ask.action?.headline, !line.isEmpty {
                    Text(line).font(.system(.footnote, design: .monospaced)).foregroundStyle(.secondary).lineLimit(2)
                }
                HStack(spacing: 6) {
                    Text(ask.origin?.keyName ?? "agent")
                    if let code = ask.bindingCode { Text("· #\(code)") }
                    if let exp = ask.expiry { Text("· ") + Text(exp, style: .relative) }
                }
                .font(.caption)
                .foregroundStyle(.secondary)
            }
        }
        .padding(.vertical, 2)
    }
}

enum Palette {
    static func risk(_ r: String) -> Color {
        switch r {
        case "high": return .red
        case "medium": return .orange
        default: return .green
        }
    }
}
