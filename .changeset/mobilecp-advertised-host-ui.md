---
'@nomi-ai/i18n': patch
---

feat(mobilecp): 设置 → 隐私与权限 → 手机新增「对外公布的地址（可选）」：填 Tailscale / Headscale /
WireGuard / Cloudflare Tunnel / frp 这类自建通道给出的主机名或 IP，配对链接就改用它（留空 = 本机局域网
IPv4），并显示当前链接公布的地址与可达路径。手机页常驻「电脑要保持开机联网」的提示。

Adds an "Advertised address (optional)" field under Settings → Privacy & Permissions → Phone so
pairing links can use a host from a user-run channel (Tailscale / Headscale / WireGuard / Cloudflare
Tunnel / frp); empty falls back to the LAN IPv4. The current pairing host and its reachability are
shown, plus a persistent keep-awake hint.
