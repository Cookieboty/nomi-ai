---
'@nomi-ai/contract': patch
'@nomi-ai/i18n': patch
---

feat(mobilecp): 设置页可开关「允许手机连接」、显示配对二维码/链接并撤销已配对设备（默认关闭）。

设置 → 隐私与权限 → 手机：默认关闭「允许手机连接」，开启后可生成配对二维码/链接，
并可撤销已配对设备；新增 `mobileCp.*` 应用契约与中英文案。隐私与安全说明补充手机控制面
默认关闭、未开启时只听回环，开启后局域网连接必须认证、链接当口令、令牌可撤销。

Settings → Privacy & permissions → Phone: "Allow phone connections" is off by default; when
enabled it shows a pairing QR code/link and lets you revoke paired devices. Adds the
`mobileCp.*` app contract and zh/en copy, and documents the off-by-default phone control plane
in the privacy & security docs.
