---
'@nomi-ai/contract': patch
'@nomi-ai/i18n': patch
---

feat(mobilecp): 短码配对必须由电脑确认这台手机后才签发令牌。

新增 `mobileCp.shortCode` / `cancelShortCode` / `confirmPair` / `rejectPair`，以及手机协议
`pair.offer`。短码 5 分钟有效、最多 5 次猜错，不进状态与日志；不能经中继配对。设置页可显示
短码并确认 / 拒绝待配对手机。现有 `nomi-phone://pair#` 链接保留。
