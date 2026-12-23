import Foundation
import Security

/// The device credential is the key to answering asks, so it lives in the Keychain, readable after the first unlock
/// (a lock-screen notification action must be able to use it) and never leaving this device.
enum Keychain {
    static let service = "com.bonesoul.unstick"

    private static func base(_ account: String) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service, kSecAttrAccount as String: account]
    }

    static func set(_ value: String, for account: String) -> Bool {
        _ = delete(account)
        var q = base(account)
        q[kSecValueData as String] = Data(value.utf8)
        q[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        return SecItemAdd(q as CFDictionary, nil) == errSecSuccess
    }

    static func get(_ account: String) -> String? {
        var q = base(account)
        q[kSecReturnData as String] = true
        q[kSecMatchLimit as String] = kSecMatchLimitOne
        var out: AnyObject?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let d = out as? Data else { return nil }
        return String(data: d, encoding: .utf8)
    }

    @discardableResult
    static func delete(_ account: String) -> Bool {
        let s = SecItemDelete(base(account) as CFDictionary)
        return s == errSecSuccess || s == errSecItemNotFound
    }
}
