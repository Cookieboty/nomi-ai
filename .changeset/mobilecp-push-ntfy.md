---
'@nomi-ai/contract': minor
'@nomi-ai/i18n': patch
---

手机控制面新增可选的推送提醒（默认关）：`mobileCp.setPush` / `mobileCp.testPush` 与
`MobileCpState.push`。只发到用户自己的 ntfy 主题（https://主机/主题），正文只有「有操作在等你批准」
「一个会话这一轮完成了」这类固定提示，不带会话内容；访问令牌只存系统钥匙串。设置页新增「推送提醒（可选）」
分组与 zh/en 文案。APNs / FCM 只能经用户自己的中继，这一版未提供。
