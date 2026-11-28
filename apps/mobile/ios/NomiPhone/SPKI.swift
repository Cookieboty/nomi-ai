import CryptoKit
import Foundation
import Security

// 证书固定值 = SHA-256(SubjectPublicKeyInfo DER) 的小写 hex，与桌面端 tls.go 的 TLSPin、配对载荷里的
// tls.spkiSha256 是同一个值。桌面端的证书固定是 ECDSA P-256，Security 框架给出的是裸公钥（04||X||Y，65 字节），
// 前面补上 P-256 的 SPKI 头（26 字节）就是 SPKI DER。别的密钥类型一律不认（返回 nil，拨号失败）。
enum SPKI {
    static let p256Header: [UInt8] = [
        0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2A, 0x86, 0x48, 0xCE, 0x3D, 0x02, 0x01,
        0x06, 0x08, 0x2A, 0x86, 0x48, 0xCE, 0x3D, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
    ]

    static func sha256Hex(_ cert: SecCertificate) -> String? {
        guard let key = SecCertificateCopyKey(cert),
              let attrs = SecKeyCopyAttributes(key) as? [CFString: Any],
              (attrs[kSecAttrKeyType] as? String) == (kSecAttrKeyTypeECSECPrimeRandom as String),
              (attrs[kSecAttrKeySizeInBits] as? Int) == 256,
              let raw = SecKeyCopyExternalRepresentation(key, nil) as Data?,
              raw.count == 65
        else { return nil }
        var der = Data(p256Header)
        der.append(raw)
        return SHA256.hash(data: der).map { String(format: "%02x", $0) }.joined()
    }

    static func isPin(_ s: String) -> Bool {
        s.count == 64 && s.allSatisfy { ("0"..."9").contains($0) || ("a"..."f").contains($0) }
    }

    // 定长比较，免得按耗时猜固定值
    static func equal(_ a: String, _ b: String) -> Bool {
        let x = Array(a.utf8), y = Array(b.utf8)
        guard x.count == y.count else { return false }
        var diff: UInt8 = 0
        for i in 0..<x.count { diff |= x[i] ^ y[i] }
        return diff == 0
    }
}
