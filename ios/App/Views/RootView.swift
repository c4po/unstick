import SwiftUI

struct RootView: View {
    @EnvironmentObject var model: AppModel

    var body: some View {
        switch model.phase {
        case .loading:
            ProgressView()
        case .needsSetup:
            OnboardingView()
        case .ready:
            AskListView()
                .sheet(item: Binding(get: { model.newAccount }, set: { model.newAccount = $0 })) { acct in
                    AgentSetupView(account: acct)
                        .interactiveDismissDisabled()
                }
        }
    }
}

extension RegisterResponse: Identifiable { var id: String { device.id } }
