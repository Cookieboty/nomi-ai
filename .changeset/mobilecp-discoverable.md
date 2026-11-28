---
'@nomi-ai/contract': patch
---

feat(mobilecp): 新增 `mobileCp.setDiscoverable`，`MobileCpState` 增加 `discoverable`：允许手机连接时
是否用 mDNS 广告控制服务（只给已配对的手机刷新电脑的 host:port）。广告里没有配对密钥、设备 token 与
私钥，不是凭据；认证、`mobilecp.v1` 协议与 TLS 公钥固定都不变。

Adds `mobileCp.setDiscoverable` and `discoverable` on `MobileCpState`: whether to advertise the control
service over mDNS when phone access is on (paired phones only). The advertisement carries no pairing
secret, device token or private key and is not a credential; auth, the `mobilecp.v1` protocol and TLS
key pinning are unchanged.
