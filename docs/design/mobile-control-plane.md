# 手机控制面（mobile control plane）

状态：内核服务（配对 / 认证 / 设备 / 监听）、会话真相源适配器（`mobilecp.SessionSource`）与进程接线都已落地；设置页「手机」标签（契约 `mobileCp.*` 过程与界面）也已落地，默认关闭。协议证明用的 PWA（原版 JavaScript、无构建步骤）由控制服务在自己的 HTTPS 来源上提供，浏览器 `Origin` 只放行这个来源。门面代码在 `apps/desktop-go/internal/core/mobilecp`，会话适配器在 `apps/desktop-go/mobilecp_sessions.go`，PWA 在 `apps/desktop-go/internal/core/mobilecp/pwa/`。

## 产品意图

手机是电脑旁的第二块屏与遥控器，不是独立的云端聊天界面。手机上看的是电脑上正在进行的事（会话、agent 标签、工具调用与权限提问），也能把话发回电脑上的会话。真相源只有一份：会话、工具、文件、CLI 登录状态、供应商密钥都留在电脑上，电脑必须开着。手机不保存任何 CLI 登录凭据或供应商 API Key，不自己跑 agent，不自己连模型。

局域网之外怎么连（用户自备 Tailscale / WireGuard / Cloudflare Tunnel / frp 等通道，契约 `mobileCp.setAdvertisedHost`）：见 [手机连接的远程可达](../features/mobile-control-reachability.md)。

## 默认关闭：`mobileCp.allowPhone`

- 开关写在 `userData/settings.json` 的 `mobileCp.allowPhone`，与 `internal/core/settings.Store` 同一个文件（`Store` 写回时保留未知键，`mobilecp.SettingsStore` 写回时保留其他键，格式一致：缩进 + 结尾换行）。
- 缺键、文件不存在、解析失败、值不是字面量 `true` 都按**关闭**处理。设置文件被写坏时宁可关着。
- 读开关不会创建或改写 `settings.json`。

## 监听地址与认证

| 开关       | 监听                                 | 谁能连                                                                   |
| ---------- | ------------------------------------ | ------------------------------------------------------------------------ |
| 关（默认） | `127.0.0.1`（`tcp4`）                | 只有本机。没有可用方法：`pair.complete` 回 `FORBIDDEN`，其余要设备 token |
| 开         | `0.0.0.0`（`tcp4`，不额外覆盖 IPv6） | 局域网里任何能连到的人，但**每个连接都必须认证**：配对密钥，或设备 token |

- 不存在「只听局域网、不认证」的形态，也不存在「URL 里藏个秘密当密码」的形态：地址本身不是凭据，连接必须先过握手校验。
- 两种监听都只说 TLS（HTTPS + 明文 WebSocket 都没有，见下面的「TLS 与证书固定」）：0.0.0.0 上没有任何明文 HTTP 口，TLS 起不来就不监听，**不回退到明文**。
- 握手（升级成 WebSocket 之前）就挡掉：必须带子协议 `mobilecp.v1`；`Origin` 非空时只放行控制服务**自己的来源**（`https://` + 本服务的 `Host`，拨号时写成 `wss://` 的同一个也算），别的网页来源一律 403（网页永远拿不到设备凭据与配对密钥）；`Host` 必须是 IP 字面量或 `localhost`（挡 DNS 重绑定）；带 token 的连接再逐个定长比对设备记录与钥匙串。
- `Origin` 的两种形态：空的（原生客户端、命令行与测试）照常放行，认证仍由 token / 配对密钥决定；非空的（浏览器一定会带）只认本服务自己的来源。**永远不用 `OriginPatterns: ["*"]`**：那等于让任意网站直接连上控制端口。放行规则见下面的「客户端」与「`Origin` 放行」两节，实现是 `service.go` 的 `originAllowed`。
- 切换开关 = 换绑监听地址并**断开所有活连接**（只关监听不会断开已升级的 WebSocket）。设备记录与钥匙串里的 token 保留：重新打开后手机直接用原 token 连回来，不用重新配对。换绑尽量保持同一个端口（有重试），配过对的手机不会因为开关切换就找不到电脑。
- 控制面进程退出（`OnShutdown` / `defer Stop`）时断开所有手机并关监听。控制服务不依赖任何窗口或契约 token：窗口都关了也不影响它。
  - 关窗口不会停控制服务，也不会停正在跑的 agent：关掉桌面角色窗口 = 收起桌面角色（持久化 `showMascot=false`，主界面不可见时打开它），不再退出应用（早先的版本里关桌面角色窗口会让整个进程退出）。只有主界面 + `closeMain=quit`、托盘「退出」或「关闭应用」才退出。退出决策由 `apps/desktop-go/internal/shell/closepolicy` 给出（有单测），窗口关闭事件本身不做任何鉴权或隐藏入口。

## 配对

- 设置页「配对新手机」生成一条链接：`nomi-phone://pair#<base64url(JSON)>`，JSON 是 `{v, host, port, secret, hostname, tls: {spkiSha256}}`。分片（fragment）不会发给任何服务器，也不进 Referer。
- 密钥 16 字节随机（hex），**一次性、5 分钟有效**。成功用掉一次即作废；重新生成会立刻作废上一条；猜错一次也会作废当前这一条（同一时间只允许一个「正在配对的手机」）。
- `tls.spkiSha256` 是控制服务证书公钥的固定值（见「TLS 与证书固定」）。它**不是**口令：可以公开，`mobileCp.state` 里同样的 `tlsPin` 与 `certUrl` 也是公共信息。分片之外不另发固定值。
- 整条链接按**口令**对待：只交给设置页显示 / 编码成二维码，不写日志、不进诊断、不推送给任何订阅者、不出现在 `State()` 里。内存里只留密钥的 SHA-256。
- 配对走控制端口上的一次性连接：连上后唯一能用的是 `pair.complete`，成功即回设备凭据并断开，手机随后用 token 重新连。
- 开关关闭、切换、控制面未监听时不能生成配对链接；进行中的配对在开关变化时作废。

## TLS 与证书固定

设计见 `tls.go`，用户可见说明见 [隐私与安全「手机连接」](../features/privacy-security.md#手机连接可选默认关)。

- **只用 TLS**：控制端口在监听上就包了 TLS（`tls.NewListener`，TLS 1.2 起），连接的第一个字节必须是 ClientHello，明文 HTTP / `ws://` 在握手前就被拒。开关关着的回环监听也一样。**不做「TLS 失败就退回明文」**。
- **长期密钥、可换证书**：私钥第一次运行时生成（ECDSA P-256）在 `userData/mobile-control/tls/key.pem`（0600），之后每次复用；自签证书（5 年）的 SAN 是 127.0.0.1、localhost 与当前局域网 IPv4。局域网地址变了就用**同一把密钥**重签，写 `cert.pem` 并记下 `cert.sans.json`。
- **固定的是公钥**：配对载荷 `tls.spkiSha256`、`hello.tls.spkiSha256`、`State().TLSPin`（契约 `mobileCp.state.tlsPin`）都是 SHA-256(SubjectPublicKeyInfo) 的小写 hex。重签证书（换 SAN / 有效期 / 地址）公钥不变，**固定值不变**，已配对的手机照常连；只有换密钥（`key.pem` 丢了 / 坏了只能重新生成）才会变，那时手机侧会看到固定值与 `hello` 不一致，应当重新配对。
- **`/cert.pem`**：`GET /cert.pem` 给**公共的证书**（PEM，不含私钥），用户可以把它装进手机 / 系统的信任里，让浏览器愿意在不跳「不安全」的情况下打开 PWA。`mobileCp.state.certUrl` 是这个地址（`https://<配对用的地址>:<端口>/cert.pem`，只在监听时才有）。换证书后 ETag 会变，手机能拿到新的那张。
- **谁能固定**：原生外壳（以后的 iOS / Android）在拨号的地方按固定值校验证书（`pinnedClient` / `PinnedTLSConfig` 是同一做法），对不上直接失败。**浏览器里的 PWA 固定不了**：JS 拿不到证书 / 公钥，也不能给 WebSocket 设校验；它只能在用户先信任这张证书之后才连得上。PWA 照样把固定值与设备 token 一起保存（`nomi.mobilecp.v1` 的 `conn.tlsPin`），供原生外壳用；`hello` 里的固定值与保存的不一样时页面提示重新配对，不在浏览器的失败握手之后再放宽。
- 没有 HTTP 回退，也没有公网隧道 / 中转（ngrok 等）：阶段 1 只走局域网。

## 设备凭据

- 成功后发 `nomi-dev-<64 位 hex>` 设备 token。**token 明文只存 OS 钥匙串**（`go-keyring`，服务名 `hostports.GoProductName`，账号 `mobile-control-device:<id>`）。
- `userData/mobile-control/devices.json`（0600，原子写）只放元信息：`id`、名称、创建 / 最后出现时间，以及 token 与配对密钥的 SHA-256 指纹（用于定长比对与审计，不含可用的明文）。设备名只做显示：去控制字符、压空白、限长。
- 钥匙串写不进去就不发凭据（失败关闭）。撤销设备 = 删元信息 + 删钥匙串条目 + 断开该设备的活连接；之后再拿这个 token 连一律 401。
- **撤销范围**：电脑是唯一能撤销任意设备的一方（设置 → 隐私与权限 → 手机，契约 `mobileCp.revokeDevice` → `Service.RevokeDevice`）。手机上的设备 token **只能撤销它自己**（`devices.revoke` 的 `id` 必须等于这条连接认证到的设备 id）；撤销别的设备（不管那个 id 有没有配对过）一律 `FORBIDDEN`，不透露对方是否存在。一台手机因此不能把别的手机踢下线。
- `devices.list` 对手机仍列出全部已配对的手机，但只有名字与时间（`id` / `name` / `createdAt` / `lastSeenAt`），没有 token、没有指纹；手机页面把「这台」标出来。
- 开发构建（`nomi_dev`）的钥匙串服务名是 `Nomi Dev`，与正式版 `Nomi` 分开，避免开发实例与正式版共用设备凭据。

## 协议 `mobilecp.v1`（受限门面，不是界面契约）

- 独立的 WebSocket 子协议 `mobilecp.v1`，JSON 行 RPC：`{id, method, params}` → `{id, result}` 或 `{id, error:{code, message}}`，帧带 `v: 1`。错误码：`BAD_INPUT` / `UNAUTHORIZED` / `FORBIDDEN` / `NOT_FOUND` / `UNAVAILABLE` / `INTERNAL`。
- 这是**白名单门面**，不是 `internal/contract` 的界面契约：桌面契约的过程不会转发到手机上（`meta.version`、`gateway.state`、`startup.set`、`conversations.runtimeSend`、`theme.set` 等在这里都是 `NOT_FOUND`）。契约 WebSocket 继续保持只听回环、只认每窗口一次性 token，`internal/contract/websocket.go` 不为此放宽。
- `hello`（自报协议版本、设备、电脑名、可用方法与能力）、`pair.complete`、`devices.list`、`devices.revoke`（只能撤自己：别的 id 回 `FORBIDDEN`，见上一节「撤销范围」；成功回 `{revoked: true}`，随后这条连接被断开）。
- 会话方法：`sessions.list`、`sessions.history`、`sessions.subscribe`、`sessions.send`、`sessions.cancel`、`sessions.approve`、`sessions.reject`。它们在 `hello.methods` 里声明为 `ready`，落到电脑上已有的真相源上（见下一节），**不另建一套会话存储**；历史与实时事件分帧推送（历史最多 200 条，单条文本有上限，`more` 表示电脑上还有更早的），不塞进一帧。
- 门面只认 `Options.Sessions` 交进来的 `mobilecp.SessionSource`：桌面接线了适配器时这些方法是 `ready`；宿主没交真相源（`Options.Sessions` 为 nil）时它们仍是 `ready`，但调用回 `UNAVAILABLE`（不是 `NOT_FOUND`），配对与设备管理照常可用。
- 手机拿不到的：供应商 API Key、网关配置、工作区写入、git、主题、CLI 登录状态。手机不持有任何 CLI / 供应商 token。
- `hello.reachability` 现在永远是 `"lan"`（同一局域网，电脑必须开着）。以后若有隧道 / 中继，是同一条认证模型下的另一条可达路径，由手机选，不改认证。

## 会话真相源适配器

适配器在 `apps/desktop-go/mobilecp_sessions.go`（`mobilecpSessionSource`），由 `main.go` 接线：

- `sessions := newMobilecpSessionSource(bundle.Conversations, bundle.ConversationRuntime, func() *harness.Orchestrator { … })` 造适配器，作为 `mobilecp.Options.Sessions` 交给 `mobilecp.New`；
- `phoneCtl` 构造好之后调 `wireMobilecpSessions(sessions, phoneCtl, bundle.RuntimeListeners, harnessOrch)`：把适配器的出口接到 `phoneCtl.SourceEvent`，再挂上运行时与编排器的事件。之前门面拿到的就只有 `UNAVAILABLE`。

会话 id 的两种形状（前缀同时挡住同名对话与标签）：

- `c:<convstore id>`：Nomi 对话。索引与消息来自 `bundle.Conversations`，发送 / 中断 / 批准走 `bundle.ConversationRuntime`，参数与 `conversations.runtimeSend` / `runtimeCancel` / `runtimeApprove` 相同。归档的对话不列、不可调。
- `t:<harness tabId>`：CLI 标签。跳过 `nomi` / `main` 标签——它们跑的就是 Nomi 对话，已经在 `c:` 那一侧；从没说过话的空标签也不列。

电脑是**唯一**的会话存储：对话在 convstore（索引 + `messages/*.jsonl`），CLI 标签在 harness 的转录里。适配器不另建存储，手机侧没有第二份持久化。

### 实时事件

不轮询文件：

- 主会话运行时的变化经 `bundle.RuntimeListeners.AddChanged` 进来，与推给对话窗口的 `conversations.runtimeChanged` 是同一条链（`InstallConversationRuntime` 留的后挂口）。同一条会话的事件合并成 50ms 一拍，只推新的消息 id、半截回答、状态与批准卡。
- CLI 标签经编排器 `Events()` 的 `event` / `tabs` / `tab-finished`：流式文本、工具调用与权限卡，标签状态，一轮结束时的最后一条完整消息与错误。
- 两者都翻成 `mobilecp.SourceEvent`，交给 `phoneCtl.SourceEvent`：门面给该会话的事件记水位（`seq` 单调递增）并推给订阅了它的连接。手机带 `after` 订阅即可拿到漏掉的、还留在日志里的事件，按 `seq` 去重。
- 水位与事件日志**只在内存里**（有界：每个会话最多 500 条 / 1MB）。桌面进程重启后水位从头开始，手机不能假设自己的旧水位还有意义——重连后要重新 `sessions.history` 补齐历史，再从返回的水位往后订阅。

### 图片

消息里只带图片**数量**（`images`），不带图片字节：手机协议上没有任何图片内容，`sessions.send` 带 `images` 一律回 `BAD_INPUT`。图片本身只在电脑上。

### 审批

- 普通工具审批（`kind: tool`）：允许 / 拒绝原样回到电脑的同一个入口（对话是 `runtime.Approve`，标签是 `ReplyPermission`），与在桌面上点的一样。
- 计划 / 恢复卡（`kind: plan`）在手机上**没有安全的默认答案**：
  - 标签的批准计划（`approve-plan`）：`sessions.approve` 回 `BAD_INPUT`，要在电脑上选（自动编辑 / 每次询问 / 继续编辑）；`sessions.reject` 是明确的「拒绝」= deny，照常下发。
  - 对话的恢复提示（恢复失败时的提示卡）：`sessions.approve` 与 `sessions.reject` 都回 `BAD_INPUT`，只能在电脑上处理（开新会话 / 回滚 / 放弃）；手机不把「拒绝」解释成回滚或放弃。

## 阶段 1 不做

mDNS 发现、隧道、中继、推送通知都不在阶段 1。手机只用配对链接里的地址连接；`hello` 里的电脑名只用于显示「哪台电脑」。

## 客户端

阶段 1 用跨平台 PWA 证明协议与体验，再决定 iOS / Android 原生外壳。内核侧不为任何单一平台设计：协议、认证、配对载荷都与客户端形态无关。

**协议证明用的 PWA**（`apps/desktop-go/internal/core/mobilecp/pwa/`，Go 侧 `//go:embed` 进程序，由 `pwa.go` 服务）：

- 由控制服务自己的 HTTPS 服务提供（`https://<控制服务地址>:<端口>/`，证书见上一节），所以页面的来源就是控制服务的来源；开关关着时同一个服务只听 `127.0.0.1`，手机上打不开。
- **第一次访问要先信任证书**：自签证书不在手机 / 浏览器的信任里，第一次打开 `https://<地址>:<端口>/` 会提示「连接不安全」；装好 `https://<地址>:<端口>/cert.pem`（或在提示里选择只信任这一次）之后才能用。PWA 自己没法替用户做这一步，也不提供 `http://` 的旁路（系统 / 浏览器信任的是**那张证书**，固定值是给原生外壳用的另一层校验）。
- 页面里的一切连接都是 TLS：WebSocket 是 `wss://<地址>:<端口>/`（`protocol.js` 的 `wsURL()`），页面来源固定 `https://`（`origin()`），配对链接解析出来的来源也是 `https://`。浏览器 JS 固定不了证书公钥（见「TLS 与证书固定」），固定值随连接信息保存，交给原生外壳在 `wsFactory` 里校验。
- 原版 JavaScript，没有构建步骤、没有外部依赖；`protocol.js` 与 DOM 无关（只管连接、配对、水位、补历史、发 / 停 / 批准），`app.js` 只做界面。以后的原生外壳可以原样复用 `protocol.js`（`wsFactory` / `store` 注入），单元测试在 `pwa_protocol.test.mjs`（`node --test`），放在嵌入目录之外，不会被当静态文件服务出去。
- 静态文件没有口令、没有设置、没有 token：没有 cookie、没有会话、没有 service worker，响应带 CSP（`connect-src 'self'`）、`no-referrer` 与 `nosniff`。
- 手机只留两样东西：设备 token 与连接信息（`nomi.mobilecp.v1`：host / port、token、设备与电脑名字、配对时间、`tlsPin`），不存配对密钥、不存供应商 Key；，界面缓存只是「上次看到的样子」，断线时只读并带断线标记。供应商 API Key / CLI 登录凭据本来就不在这条协议上。
- 设备页只提供「撤销这台」：只有正在用的这台手机有撤销按钮，别的已配对设备照常列出（名字与上次连接时间），但写着「在电脑『设置 → 隐私与权限 → 手机』撤销」，没有按钮。这和协议上的范围一致——手机不能撤别人。
- 不是「放在固定域名上的网页」：PWA 由控制服务自己提供，不另部署到云端。

## `Origin` 放行

`serve` 在升级成 WebSocket 之前看 `Origin`：

- 空 `Origin`：放行（原生客户端、命令行与测试）。认证仍靠设备 token 或一次性配对密钥。
- 非空 `Origin`：只放行控制服务自己的来源，也就是 `https://` + 本服务的 `Host`（浏览器从本服务的页面发起的连接带的就是它）。同一个主机与端口的 `http://` / `ws://` 来源、不同主机 / 端口、`null`、带认证信息或路径的 URL 一律 403。
- 永远不用 `OriginPatterns: ["*"]`。现在不维护「明确列出的应用 origin」白名单：PWA 与协议同源，没有第二个要放行的网页来源。以后若要支持别的来源，只能一个个列出来，并且和这里一样有测试覆盖。

实现与测试：`service.go` 的 `originAllowed`，`mobilecp_test.go` 的 `TestOriginAllowlist` / `TestPWAServedFromOwnOrigin` / `TestUpgradeRequiresSubprotocolAndRejectsBrowserOrigins`。

## 设置页

入口：设置 → 隐私与权限 → 手机（隐私分区的第四个标签，在「数据导出」之后；深链接 `privacy` + `phone`）。视图在 `packages/ai-chat/src/components/SettingsView/MobileCpSettings.tsx`，客户端在 `services/mobileCpClient.ts`。

契约（`packages/contract/src/app/shell.ts`，`surfaces` 只给 chat / settings，事件 `mobileCp.changed` 给 `chat` / `settings`）：

| 过程                     | 作用                                                                                 |
| ------------------------ | ------------------------------------------------------------------------------------ |
| `mobileCp.state`         | 开关、监听地址、进行中的配对还剩几秒、已配对的手机                                   |
| `mobileCp.setAllowPhone` | 「允许手机连接」：打开 = 绑到局域网，关闭 = 只听回环并断开所有手机                   |
| `mobileCp.pairingLink`   | 生成一次性配对链接（5 分钟），连同内核编码的二维码 data URL，只返回一次              |
| `mobileCp.cancelPairing` | 作废进行中的配对链接                                                                 |
| `mobileCp.revokeDevice`  | 撤销一台手机（删元信息与钥匙串里的 token，断开它的连接）；这是撤销任意设备的唯一入口 |

约定：

- **默认关闭**。「允许手机连接」开关的状态只来自 `mobileCp.state`：没读到之前显示为关、不可点，读失败也一直是关。打开前先确认「会在局域网上监听」；关闭即回到只听 `127.0.0.1`。
- **口令不进 State**。`MobileCpState` 没有配对口令、配对链接、设备 token 或指纹；配对链接只在 `pairingLink` 的结果里出现一次。视图把它留在内存里（二维码直接用内核返回的 `qrDataUrl`，不自己编码），过期 / 取消 / 关掉开关后整条丢掉，不写日志、不进错误消息。
- 没有契约传输（浏览器预览）时不渲染这一页。
- 文案在 `packages/i18n/src/locales/{zh,en}/ui/chat-settings.json`（`ui.chat-settings.mobile-*`），Go 侧词典经 `pnpm i18n:sync` 同步。

还没做：原生外壳（iOS / Android）、推送通知 / 隧道（阶段 1 都不做）。已做：背景驻留 —— 关闭桌面角色（mascot）窗口不再退出进程，只收起桌面角色，控制服务与正在跑的 agent 继续运行（`internal/shell/closepolicy`，见上文「默认关闭」一节）。

## mDNS（仅已配对发现，可选）

- 服务类型 `_nomimobilecp._tcp.local.`，实例名 = 电脑名。只有在「允许手机连接」开着、`mobileCp.discoverable` 没关（缺键 = 开，显式 `false` = 关；契约 `mobileCp.setDiscoverable`）、控制服务确实在局域网上监听且没停的时候才广告；任何一条不满足就立刻撤回。实现见 `internal/core/mobilecp/discovery.go`（`github.com/libp2p/zeroconf/v2`）。
- TXT 只有公开信息：`role`、`proto=1`、非秘密实例 id、地址提示、电脑名、TLS 公钥固定值（配对链接与 `/cert.pem` 里本来就有）。没有配对密钥、设备 token、私钥。
- 广告不是凭据：看到广告连不上（照样要设备 token），也不能省掉配对（新手机仍然要扫 / 粘配对链接）。已配对的手机只用它在电脑换了 IP / 端口后刷新 host:port，然后用保存的 token + 公钥固定值重连；固定值对不上就拒绝，不因为 mDNS 而信任新地址。
- 浏览器里的 PWA 浏览不了 mDNS：`protocol.js` 的 `discover()` 默认是空操作，只有原生外壳会注入真实实现。

## 手机页内的实时提示与离线文案

- 页内提示（toast），不是系统通知，也不申请通知权限（系统推送见三期）。来源只有已经订阅的 `mobilecp.v1` 事件流：`PhoneClient` 的可选 `streamEvents` 回调把去重后的新事件交给 `createHintTracker()`（`pwa/protocol.js`，纯函数，有单测）。
- 规则：某张审批卡（`session.approval`）按卡片 id 只提示一次；`session.update` 从 running / waitingApproval 回到 idle 时提示「这一轮结束了」；`session.error` 提示出错。只在流活着且在线时提示：断线后补回来的旧事件不当作「刚刚」，也不显示「还在跑」。只有手机订阅着的会话才会提示（列表里没订阅的会话不会）。
- 离线 / 连接中的横幅与连接说明统一写明：电脑可能已经休眠、断网或关机；会话、工具与 agent 都在电脑上，不在云端运行；断线时手机只能看缓存（只读）。

## 可选中继（三期）：端到端加密

三期加一个**可选中继**：用户在任意地方自托管，本地网络连不上时，桌面与手机经它转发字节。中继只是转发管道，**默认关闭**，**不存任何东西**，**永远不是真相源**。电脑必须在线（休眠 / 断网 / 关机 = 连不上）；会话、工具、agent 仍在电脑上跑，手机经中继看到的还是同一套 `mobilecp.v1`（解密后一字节不变）。

加密层：Go `internal/core/mobilecp/relaycrypto` 与浏览器 `pwa/relaycrypto.js`，两边用同一份测试向量（`relaycrypto/testdata/vectors.json`）互相校验。`Session` 的 Seal / Open 都串行执行（Go 用互斥锁，JS 用 Promise 链），并发解同一帧也只有一次能通过。

### 密钥与邮箱

- `relayKey`：配对时生成的 32 个随机字节，桌面与**这台**手机各存一份，与设备 token 完全分开。中继从来看不到它。
  - 桌面：`pair.complete` 生成，明文存 OS 钥匙串（条目 `mobile-control-relay:<deviceId>`，与 token 同一服务名），`devices.json` 只记公开的 `relayMailbox`（mailboxId），不存 key 也不存 `relayAuth`；返回值 `relay: {key, mailbox}` 与 token 一起交给手机。撤销（`devices.revoke` / `revokeAll`）连钥匙串条目一起删。
  - 本机制之前配对的设备没有 `relayKey`（`devices.json` 里没有 `relayMailbox`）：它们照常用 token 直连，只是**用不了中继**，要重新配对才会生成。
- HKDF-SHA256（salt 为空，ikm = `relayKey`）派生：
  - `mailboxId`（info `nomi-mobilecp-relay/v1/mailbox`，16 字节，base64url 无补位）—— 邮箱名，公开给中继；
  - `relayAuth`（info `nomi-mobilecp-relay/v1/auth`，32 字节，base64url 无补位）—— 加入邮箱的能力，发给中继；中继只知道它，推不出 `relayKey`。
- 每次连接一次握手（防止重连后 nonce 复用）：每边发 1 字节版本 `0x01` + 1 字节角色（`0x44` 桌面 / `0x50` 手机）+ 32 字节随机盐。会话密钥：salt = `desktopSalt || phoneSalt`，info `.../d2p`（桌面→手机）与 `.../p2d`（手机→桌面），各 32 字节 AES-256-GCM 密钥。
- 数据帧：1 字节版本 `0x01` + 8 字节大端 counter（每条连接每个方向从 0 开始，严格递增）+ AES-256-GCM 密文与 tag。nonce = 4 个 0 字节 || counter；AAD = 版本 || 发送方角色 || `mailboxId`（ASCII）。明文是一条 `mobilecp.v1` JSON 消息。counter 上限 2^56−1：数据帧第 2 个字节（counter 最高字节）恒为 0，所以与握手帧（第 2 个字节是 `D` / `P`）靠 `IsHandshake` / `isHandshake` 区分；用完就返回 nil / null，调用方换一条新连接重新握手。

### 中继能看到什么、看不到什么

**能看到**：`mailboxId` 与 `relayAuth`（它要据此把两边放进同一个邮箱）、每帧的密文长度（近似于明文长度）、收发方向、时间、连接的两端 IP 与端口、连接频率与时长。仅凭这些它推不出 `relayKey`、设备 token、任何 `mobilecp.v1` 明文。

**看不到**：`relayKey`、设备 token、会话内容、命令与审批、任何 `mobilecp.v1` 明文。密钥永不出现在日志、错误消息或可打印的结构里。

### 威胁模型

- 恶意中继可以**丢弃、延迟、重排、重放**帧：丢弃 / 延迟只表现为「连不上或很慢」；重放被拒绝（counter 不大于已收过的最大值即 `ErrReplay`，且失败不推进计数器），改过的帧认证失败、被拒绝（`ErrAuth`），版本不对是 `ErrBadFrame`。上一条连接的帧在新连接上解不开（盐变了）。
- 它**不能读**（没有密钥）也**不能伪造**（GCM + AAD 绑住 `mailboxId` 与方向；`mailboxId` 不同的帧、别的 `relayKey` 的帧都解不开）。
- 它仍然能观察到**元数据**（谁在什么时候、大概多少流量），中继自己知道哪些 IP 连着；要隐藏这些只能不用中继（局域网直连，见上文）。
- 默认关闭；用户明确开启自己托管的中继才用。电脑必须保持在线，中继**不是**真相源：中继没了、数据没了都不丢内容，重连后以电脑为准。

### 实现与测试

- Go：`apps/desktop-go/internal/core/mobilecp/relaycrypto`（`relaycrypto.go`，只用标准库：`crypto/hkdf`、`crypto/aes`、`crypto/cipher`、`crypto/sha256`、`crypto/rand`）。API：`NewRelayKey`、`Derive`、`NewHandshake`、`ParseHandshake`、`NewSession` → `Session.Seal` / `Session.Open`；错误是 sentinel `ErrReplay` / `ErrBadFrame` / `ErrAuth`（`ErrKey`）。
- JS：`apps/desktop-go/internal/core/mobilecp/pwa/relaycrypto.js`（ES module，只用 `crypto.subtle`；浏览器与 Node ≥ 20 都能跑）。同上 API 的 async 版本：`newRelayKey()`、`derive()`、`newHandshake()`、`parseHandshake()`、`newSession()` → `{seal, open}`，字节一律 `Uint8Array`，错误是 `RelayCryptoError`（code `BAD_FRAME` / `AUTH` / `REPLAY` / `KEY`）。
- 共享测试向量 `relaycrypto/testdata/vectors.json`：固定 `relayKey`、两边盐、预期的 `mailboxId` / `relayAuth`，以及两个方向 counter 0..2 的整帧。Go 测试校验该文件（`go test ... -run Vectors -update` 重新生成），`relaycrypto.test.mjs`（`node --test`）用同一份文件验证 JS 封出的帧与 Go 逐字节相同、能解开 Go 的帧；Go 测试 `TestVectorsInteropJS` 反过来跑这个 JS 测试。

## Flutter 手机 App（原生渲染）

桌面自带的手机网页（PWA）在手机上不够流畅，iOS / Android 端改用 Flutter 重写（`apps/mobile`），界面原生渲染，不套 WebView、不复用 PWA 的页面。协议不变（`mobilecp.v1`、中继 v1），Dart 重新实现客户端。桌面端控制服务里那份 PWA 暂时保留（见验收缺口说明）。

### 界面调研（2026-11）

| 产品                                 | 结构                                                                                | 可借鉴                                                                                   | 不照搬                                                     |
| ------------------------------------ | ----------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- | ---------------------------------------------------------- |
| Claude（Code 标签 + Remote Control） | 会话列表 → 会话；在线的本机会话带电脑图标和绿点                                     | 远程会话就是普通会话，状态用一个小圆点；权限请求一直挂着等你回答；推送只说「需要你决定」 | 聊天、项目、模型选择等一级入口（我们只有一台电脑上的会话） |
| ChatGPT                              | 单栈：抽屉里是历史，主区是一条对话，底部是输入框                                    | 对话流里用户消息靠右浅底、助手消息无气泡全宽；流式时只追加文字，不跳动                   | 抽屉（会话少、切换靠返回就够）                             |
| Cursor（iOS）                        | 仓库优先的列表 → 任务；底部输入框直接发起                                           | 缓存优先：先显示本地缓存再同步；完成 / 需要输入时推送；明说「不是 IDE」                  | 仓库 / 分支选择、PR 审阅（不在我们范围）                   |
| GitHub Mobile                        | 底部 4–5 个标签；会话列表按状态筛选，可停止会话                                     | 状态筛选、停止按钮放在会话里而不是列表上                                                 | 底部标签栏（我们的一级目的地只有一个）                     |
| Termius                              | 底部标签：Vault / Connections / Profile；连接状态 working / waiting / done / failed | 连接状态的四态用词与「一眼看出在等你」                                                   | 终端、键盘扩展（手机不是第二个终端）                       |

### 界面原则

1. **单栈，不要底部导航。** 一级目的地只有「这台电脑上的会话」：列表 → 会话两层；设置从列表右上角进。配对页只在没配对时出现。
2. **状态先于内容。** 顶栏一行写清连接：直连（局域网 / 你的通道 / 本机）、中继、离线（并说明电脑要开着）。会话行只有标题、一行状态和时间；在等你批准的会话排前面、带强调色圆点。
3. **单色 + 一个强调色。** 正文黑 / 白与两档灰，强调色只用在：在等你的提示、主操作按钮、发送按钮。错误用文字说明，不靠红色大块。跟随系统深浅色。
4. **常用操作一步到。** 列表里点一下进会话；会话里批准 / 拒绝、发消息、停止都在屏幕下半部一下点到；扫码配对在空状态页中间。
5. **审批卡钉在输入框上方。** 一张卡一件事：工具名 + 一行摘要 + 两个等宽按钮（「拒绝」描边、「批准」实心强调色）；计划类卡片只给「拒绝」并说明要在电脑上批准。多张卡时显示「还有 n 张」，一次只答一张。
6. **会话流像阅读。** 用户消息靠右、浅底圆角；助手消息全宽、无气泡；工具 / 系统消息一行小号灰字。流式中的那一条只重绘它自己，末尾一个细光标；新内容到来时只有贴底才自动跟随，往上翻时出「回到最新」。
7. **少层级、少装饰。** 没有卡片阴影、没有分隔线以外的边框；留白按 8 的倍数；标题一个字号、正文一个字号、辅助一个字号。
8. **流畅优先。** 列表与会话流都用懒加载的虚拟列表；流式增量只更新单条消息；过场用系统默认的页面转场，不加自定义动画；缓存优先，先画缓存再同步。
9. **中英双语。** 跟随系统语言，设置里可改；文案短，动词开头。
