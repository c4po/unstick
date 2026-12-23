import Foundation
import os

/// One place for diagnostics. In a debug build it also writes to stderr, which `devicectl device process launch --console`
/// shows live (unified-log entries from a phone are not available to the Mac).
enum Log {
    private static let logger = Logger(subsystem: "com.bonesoul.unstick", category: "app")

    static func event(_ message: String) {
        logger.info("\(message, privacy: .public)")
        #if DEBUG
        let t = Date().formatted(.dateTime.hour().minute().second())
        fputs("UNSTICK|\(t)|\(message)\n", stderr)
        #endif
    }
}
