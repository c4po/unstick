import LocalAuthentication

enum Biometric {
    /// Face ID / Touch ID, falling back to the passcode. Used before approving a high-risk ask (DESIGN: high risk needs the app + Face ID).
    static func authenticate(reason: String) async -> Bool {
        let ctx = LAContext()
        var err: NSError?
        guard ctx.canEvaluatePolicy(.deviceOwnerAuthentication, error: &err) else { return false }
        return (try? await ctx.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason)) ?? false
    }
}
