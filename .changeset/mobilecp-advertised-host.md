---
'@nomi-ai/contract': patch
---

feat(mobilecp): 新增 `mobileCp.setAdvertisedHost`，配对链接可改用用户自备通道（Tailscale / Headscale /
WireGuard / Cloudflare Tunnel / frp）给出的主机名或 IP；`MobileCpState` 增加 `advertisedHost`、
`pairingHost` 与 `pairingReachability`。认证、`mobilecp.v1` 协议与 TLS 公钥固定都不变。

Adds `mobileCp.setAdvertisedHost` so the pairing link can advertise a host from a user-provided
channel, plus `advertisedHost` / `pairingHost` / `pairingReachability` on `MobileCpState`. Auth,
the `mobilecp.v1` protocol and TLS key pinning are unchanged.
