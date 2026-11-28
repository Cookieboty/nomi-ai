---
'@nomi-ai/contract': minor
'@nomi-ai/i18n': patch
---

feat(mobilecp): 可选的自托管中继进入契约与设置页（默认关）。新增 `mobileCp.setRelay`
（`{ enabled, url, accessSecret? }`，打开时必须是合法的 `wss://`，`ws://` 只给本机回环测试）与
`MobileCpState.relay`（开关、地址、是否存了访问口令、应连 / 已连的手机邮箱数、最近一次失败的类别）；
设备可带公开的 `relayMailbox`。访问口令只进系统钥匙串，状态里永远没有口令与中继密钥。设置 → 隐私与
权限 → 手机在「允许手机连接」开着时显示中继分组与 zh/en 文案：中继只转发端到端加密的密文，不是
真相源、不是必需的托管服务，电脑仍然要开着；配对不能经中继进行。

Adds the optional self-hosted relay (off by default) to the contract and settings: `mobileCp.setRelay`
(`wss://` required to enable; `ws://` only on loopback for local testing) and `MobileCpState.relay`
(switch, address, whether an access secret is stored, mailbox worker counts and the last error class).
The access secret lives only in the system keychain. The settings page explains that the relay only
forwards end-to-end encrypted ciphertext, is never the source of truth, and pairing never goes through it.
