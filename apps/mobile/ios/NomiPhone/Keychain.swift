import Foundation
import Security

// 连接信息（设备 token、中继密钥、地址、证书固定值）只存在系统钥匙串里：
//   - kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly：开机解锁过一次之后可读，不进 iCloud 钥匙串、
//     不随备份迁到别的设备（换手机就重新配对，旧设备可以在电脑上撤销）；
//   - 只有桥（native-bridge.js）允许的那一个键会写进来；没有供应商 API Key / CLI 令牌。
enum Keychain {
    static let service = "ai.nomi.phone.mobilecp"
    static let allowedKeys: Set<String> = ["nomi.mobilecp.v1"]

    private static func query(_ key: String) -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: key,
        ]
    }

    static func get(_ key: String) -> String? {
        guard allowedKeys.contains(key) else { return nil }
        var q = query(key)
        q[kSecReturnData as String] = true
        q[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        guard SecItemCopyMatching(q as CFDictionary, &item) == errSecSuccess,
              let data = item as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    @discardableResult
    static func set(_ key: String, _ value: String) -> Bool {
        guard allowedKeys.contains(key) else { return false }
        let data = Data(value.utf8)
        let update: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let status = SecItemUpdate(query(key) as CFDictionary, update as CFDictionary)
        if status == errSecSuccess { return true }
        guard status == errSecItemNotFound else { return false }
        var add = query(key)
        add.merge(update) { _, new in new }
        return SecItemAdd(add as CFDictionary, nil) == errSecSuccess
    }

    static func remove(_ key: String) {
        guard allowedKeys.contains(key) else { return }
        SecItemDelete(query(key) as CFDictionary)
    }

    static func snapshot() -> [String: String] {
        var out: [String: String] = [:]
        for key in allowedKeys {
            if let v = get(key) { out[key] = v }
        }
        return out
    }
}
