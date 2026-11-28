---
'@nomi-ai/i18n': patch
---

feat(mobilecp): 设置 → 隐私与权限 → 手机新增「让已配对的手机在局域网里找到这台电脑（mDNS）」开关，
只在「允许手机连接」开着时显示，跟着 `MobileCpState.discoverable` 走。广告里只有地址、电脑名与证书
公钥，没有配对密钥或设备凭据；新手机仍然要用配对链接，浏览器里的手机页用不上，原生外壳可以。

Adds a "Let paired phones find this computer on the LAN (mDNS)" switch under Settings → Privacy &
Permissions → Phone, shown only while "Allow phone connections" is on and bound to
`MobileCpState.discoverable`. The announcement carries no pairing secret or device credentials; new
phones still need a pairing link, and only native shells can browse mDNS.
