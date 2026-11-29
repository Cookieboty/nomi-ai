# 手机控制面：验收缺口

这份说明列出手机控制面（局域网 TLS、配对、mDNS、可选中继、ntfy 推送、原生 App）**哪些已经自动验证、哪些还没有验收**，
以及每一项怎么在真实环境里验收。没有列为「已自动验证」的能力，都不应当当作已经可用。

手机始终只是电脑旁边的第二块屏 / 遥控器：会话、工具、文件与 CLI 登录状态都在电脑上，**电脑必须开着并在线**。

## 已经自动验证的

都在开发机的自动化测试里跑（Linux，`go test -race`、`flutter test`、Vitest），没有真机、没有真实的桌面窗口：

| 范围                                                                                                                                                                                  | 测试                                                                                    |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| 控制服务：仅 TLS、配对与短时口令、token 鉴权、会话列表 / 历史 / 订阅 / 发送 / 审批 / 中断、只能撤销本机设备                                                                           | `apps/desktop-go/internal/core/mobilecp/*_test.go`                                      |
| 对外公布的地址、mDNS 广告（只给已配对手机，仍核对 token 与公钥固定值）                                                                                                                | `mobilecp_test.go`、`discovery_test.go`、`apps/mobile/test`                             |
| 中继加密层：Go 与 Dart 共用测试向量，逐字节一致；重放 / 篡改 / 错邮箱被拒                                                                                                             | `relaycrypto`（含 `TestVectorsInteropDart`）、`apps/mobile/test/relay_crypto_test.dart` |
| 中继服务只转发密文、访问口令、一个邮箱一条手机连接                                                                                                                                    | `apps/desktop-go/internal/mobilecprelay`                                                |
| **手机 App 的 Dart 客户端 → 真实中继 → 真实电脑**：按设置页那条 `nomi-phone://pair#…` 链接配对 → 直连批准 → 错指纹被拒 → 离开局域网经中继连回（`relay.auth`、实时事件、拒绝、发消息） | `TestDartClientEndToEnd`                                                                |
| 控制服务不提供网页：普通 HTTP 请求一律 404，带 `Origin` 的握手一律 403                                                                                                                | `TestNoBrowserPages`、`TestBrowserOriginsRejected`                                      |
| ntfy 推送：默认关、只发固定提示、不含内容；批准去重、60 秒 / 5 秒限流；有手机正看着这个会话时不推；不跟随重定向                                                                       | `push_test.go`（假的 ntfy）                                                             |
| 设置页：开关、配对、撤销、对外地址、可发现、中继、推送的契约 / 处理函数与界面组件                                                                                                     | `shellhandlers` 测试、`packages/ai-chat` 的 Vitest                                      |

## 还没有验收的

### 1. 桌面 GUI（真实窗口）

设置页只在 Vitest（jsdom）和处理函数测试里验证过；**没有在真实的桌面应用窗口里点过**，开发环境也不构建桌面程序本体。
没验过：扫码配对的二维码能被手机相机识别、关闭窗口后进程常驻与「电脑要保持开机」提示、各分组的状态刷新、
系统防火墙首次弹窗（Windows / macOS）、浅色 / 深色与中英文排版。

验收：在 macOS / Windows / Linux 各装一次桌面应用 → 设置 → 隐私与权限 → 手机，逐个打开开关，用真手机扫码配对、撤销、
重新配对；改对外地址、开关可发现、填中继与推送并点「发送测试推送」，核对分组里的状态文字。

### 2. 系统钥匙串（桌面）

设备 token、中继密钥、中继访问口令、推送令牌都存在系统钥匙串（`go-keyring`）；测试里用的是内存替身。
没验过：macOS Keychain、Windows 凭据管理器、Linux Secret Service（以及没有 Secret Service 的桌面）上的真实读写与报错。

### 3. 真机上的手机 App

手机 App（`apps/mobile`）**没有在任何真机上运行过**，只在 Linux 上编出了 Android debug APK，界面只在 widget 测试里验证过。
没验过：扫码 / 深链接配对、Keychain / Keystore 的真实读写（含 iOS 删 App 重装后清掉残留凭据）、Android 的 MulticastLock 与 iOS
本地网络权限弹窗下的 mDNS、证书固定回调在真机 TLS 栈上的行为、切后台 / 锁屏后的重连、Wi-Fi 与蜂窝网络之间切换。

验收：在 iPhone 与 Android 真机上各装一次，按「扫码配对 → 局域网 → 换网络走中继 → 批准 / 拒绝 / 停止 → 撤销」走一遍；
另外用浏览器或相册打开一条 `nomi-phone://pair#…` 链接，确认深链接能拉起 App 并配对。

### 4. 真实网络

- 局域网：路由器的客户端隔离、组播被过滤时 mDNS 找不回电脑（应退回原地址 / 中继）、多网卡电脑公布哪个地址。
- 用户自备通道（Tailscale / WireGuard 等）下的对外公布地址。
- 中继：真实部署在 Caddy / nginx 之后的 `wss://`、空闲连接被代理掐断后的重连、移动网络下的延迟。经中继时一次只能实时看一个会话（已知限制）。

### 5. 推送（真实 ntfy）

测试里用的是假的 ntfy 服务。**没有**用真实的 ntfy 服务器（自托管或 ntfy.sh）和手机上的 ntfy 应用收过推送：
访问令牌 / 访问控制、锁屏上显示的文字、中文标题的编码、限流在真实使用里的感受。

验收：自托管 ntfy 并开访问控制 → 设置里填 `https://服务器/主题` 与令牌 → 手机 ntfy 应用订阅 → 「发送测试推送」→
让一个会话请求批准、跑完一轮，锁屏上只应看到固定提示，没有标题、消息、命令或电脑名。

**APNs / FCM 没有实现**：按约定只能经用户自己的中继、用用户自己的推送凭据转发，还没有写。

### 6. 原生 App（Flutter）

之前基于 WebView 的原生外壳与桌面端自带的手机网页（PWA）都已删除，手机只用 Flutter 原生渲染的 App。现状：

- 已做：Dart 客户端（`lib/core`）、系统钥匙串与文件缓存（`lib/platform`）、Android / iOS 应用配置；`flutter test` 与 Go 侧 `TestDartClientEndToEnd` 通过。
- 界面已按 9 条原则做完（`lib/ui`）：会话列表带连接状态行、等批准的排最前；会话流按消息增量重绘、「回到最新」；
  审批卡固定在输入框上方；输入框带停止；设置里有设备列表、撤销本机、忘记电脑、语言；扫码 / 粘贴 / 深链接配对；中英文。
  这些只在 widget 测试（内存里的假电脑）和截图测试里验证过。
- **界面没在真机上验过**：相机扫码、深链接冷启动、键盘遮挡与安全区、系统字体缩放、VoiceOver / TalkBack 朗读、
  长会话的滚动流畅度、切后台回来的重连，都要真机看。
- 2026-11-29 按新视觉规范（见设计文档「视觉规范」）重做了全部页面；往上翻时流式消息把视图顶走的问题已修（滚动物理同帧补偿），
  有 widget 测试。新样式只在截图测试（Linux 上 Roboto + Noto Sans SC 渲染）里看过，真机上的 PingFang / SF 渲染、深色模式观感都没看过。
- **iOS 没有构建**：Linux 上编不了 iOS，Info.plist 只做了静态检查；要在 macOS + Xcode 上构建、签名、真机运行。
- **没有签名、没有上架**：包名已定（Android `agents.nomi.nomi_mobile`，iOS `agents.nomi.nomi-mobile`，Bundle ID 不允许下划线），但还没有上架配置与发布签名；Android 只编了 debug APK（调试签名）。
- **没有系统推送**：APNs / FCM 没有实现（见上一节）。
- 之前用浏览器打开手机页的用户：电脑升级后那个页面没有了，要装 App、重新配对一次（浏览器里存的设备凭据不会迁移到 App）。

### 7. 已知的测试不稳定

`mobilecprelay` 的 `TestForwardBothDirections` 与 `mobilecp` 一起在 `-race` 下并行跑时，偶尔在 5 秒等待上超时；单独跑稳定通过。
这是测试在高负载下的时间余量问题，不是协议问题，还没处理。

## 延伸

- [手机连接的通道与可达性](mobile-control-reachability.md)
- [设计与契约：手机控制面](../design/mobile-control-plane.md)
