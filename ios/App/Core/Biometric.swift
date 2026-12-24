import LocalAuthentication

enum Biometric {
    /// Face ID / Touch ID, falling back to the passcode. Used before approving a high-risk ask (a high-risk ask can only be approved in the app, after Face ID).
    static func authenticate(reason: String) async -> Bool {
        let ctx = LAContext()
        var err: NSError?
        guard ctx.canEvaluatePolicy(.deviceOwnerAuthentication, error: &err) else { return false }
        return (try? await ctx.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason)) ?? false
    }
}
