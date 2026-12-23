import SwiftUI

// Placeholder: M2 builds the real app (onboarding, pending list, detail, answer, key management).
// This shell exists so Xcode can register the identifiers and signing profiles.
@main
struct UnstickApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}

struct ContentView: View {
    var body: some View {
        VStack(spacing: 12) {
            Image(systemName: "hand.tap").font(.system(size: 48))
            Text("Unstick").font(.largeTitle.bold())
            Text("M2 placeholder").foregroundStyle(.secondary)
        }
        .padding()
    }
}
