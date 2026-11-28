# 手机控制面：验收缺口

这份说明列出手机控制面（局域网 TLS、配对、mDNS、可选中继、ntfy 推送、原生外壳）**哪些已经自动验证、哪些还没有验收**，
以及每一项怎么在真实环境里验收。没有列为「已自动验证」的能力，都不应当当作已经可用。

手机始终只是电脑旁边的第二块屏 / 遥控器：会话、工具、文件与 CLI 登录状态都在电脑上，**电脑必须开着并在线**。

## 已经自动验证的

都在开发机的自动化测试里跑（Linux，`go test -race`、`node --test`、Vitest），没有真机、没有真实的桌面窗口：

| 范围                                                                                                            | 测试                                                                                                   |
| --------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| 控制服务：仅 TLS、配对与短时口令、token 鉴权、会话列表 / 历史 / 订阅 / 发送 / 审批 / 中断、只能撤销本机设备     | `apps/desktop-go/internal/core/mobilecp/*_test.go`                                                     |
| 对外公布的地址、mDNS 广告（只给已配对手机，仍核对 token 与公钥固定值）                                          | `advertise*_test.go`、`discovery*_test.go`、`pwa_protocol.test.mjs`                                    |
| 中继加密层：Go 与 JS 共用测试向量，逐字节一致；重放 / 篡改 / 错邮箱被拒                                         | `relaycrypto`、`relaycrypto.test.mjs`                                                                  |
| 中继服务只转发密文、访问口令、一个邮箱一条手机连接                                                              | `apps/desktop-go/internal/mobilecprelay`                                                               |
| **手机页 → 真实中继 → 真实电脑**：配对 → 直连 → 离开局域网经中继连回、`relay.auth`、经中继禁止 `pair.complete`  | `TestPWAOverRelayEndToEnd`                                                                             |
| ntfy 推送：默认关、只发固定提示、不含内容；批准去重、60 秒 / 5 秒限流；有手机正看着这个会话时不推；不跟随重定向 | `push_test.go`（假的 ntfy）                                                                            |
| 原生外壳的桥 + 真实手机页客户端 + 真实电脑与中继：凭据只进「钥匙串」、直连带固定值、固定值不对时外壳不拨号      | `TestNativeShellBridgeEndToEnd`（外壳一侧在 Node 里模拟）、`apps/mobile/shared/native-bridge.test.mjs` |
| 设置页：开关、配对、撤销、对外地址、可发现、中继、推送的契约 / 处理函数与界面组件                               | `shellhandlers` 测试、`packages/ai-chat` 的 Vitest                                                     |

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

### 3. 真机上的手机页（浏览器）

没在真实的 iOS Safari / Android Chrome 上验收：安装 `/cert.pem` 并真正信任、离线外壳（service worker）只在证书被信任时才注册、
切后台 / 锁屏后的重连、Wi-Fi 与蜂窝网络之间切换、添加到主屏幕。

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

### 6. 原生外壳（`apps/mobile`）

开发环境里没有 Xcode / Swift、JDK / Android SDK / Gradle，也没有真机和签名：

- **Swift 与 Kotlin 代码没有编译过**，也没有跑过；`project.yml`（XcodeGen）与 Gradle 脚本没有实际生成 / 同步过。
- **没有签名**：没有 Apple 开发者 Team、描述文件、Android release keystore；没有商店包。签名与发布由用户自己完成。
- 需要在真机上确认的假设：
  - iOS：`nomi-app://` 自定义 scheme 的页面是安全上下文（WebCrypto、ES 模块可用）；`URLSessionWebSocketTask` 在服务器信任挑战里按 SPKI 固定值放行局域网 IP 的自签证书，且 ATS（`NSAllowsLocalNetworking`）不拦；本地网络权限弹窗；相机扫二维码打开 `nomi-phone://pair`。
  - Android：系统 WebView 支持 `WEB_MESSAGE_LISTENER` 与 `DOCUMENT_START_SCRIPT`（不支持时外壳直接不启动）；OkHttp 的固定值校验；Keystore 在不同厂商机型上的表现。
  - 两端：切后台后 WebSocket 被系统挂起后的重连；钥匙串条目在卸载重装、换机后的行为（设计上不随备份迁移，换机需重新配对）。
- **原生层的 mDNS 发现没有实现**（桥支持注入，外壳还没写），外壳里电脑换 IP 时只能靠原地址或中继。

验收：按 `apps/mobile/README.md` 用自己的签名构建到真机 → 用桌面生成的配对链接 / 二维码配对 → 局域网直连 → 关 Wi-Fi 走中继 →
撤销后手机回到未配对；用抓包或自签的冒充服务确认固定值不对时连不上；在系统设置里确认凭据不在普通存储 / 备份里。

### 7. 已知的测试不稳定

`mobilecprelay` 的 `TestForwardBothDirections` 与 `mobilecp` 一起在 `-race` 下并行跑时，偶尔在 5 秒等待上超时；单独跑稳定通过。
这是测试在高负载下的时间余量问题，不是协议问题，还没处理。

## 延伸

- [手机连接的通道与可达性](mobile-control-reachability.md)
- [设计与契约：手机控制面](../design/mobile-control-plane.md)
- [原生外壳说明](../../apps/mobile/README.md)
