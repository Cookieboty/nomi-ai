# 手机控制面（mobile control plane）

状态：内核服务（配对 / 认证 / 设备 / 监听）、会话真相源适配器（`mobilecp.SessionSource`）与进程接线都已落地；设置页「手机」标签（契约 `mobileCp.*` 过程与界面）也已落地，默认关闭。手机端只有原生渲染的 Flutter App（`apps/mobile`）：控制服务只说 WebSocket，不提供网页、静态文件或证书下载，带 `Origin` 的握手（只有浏览器里的网页会带）一律拒绝。门面代码在 `apps/desktop-go/internal/core/app/mobilecp`，会话适配器在 `apps/desktop-go/mobilecp_sessions.go`。

## 产品意图

手机是电脑旁的第二块屏与遥控器，不是独立的云端聊天界面。手机上看的是电脑上正在进行的事（会话、agent 标签、工具调用与权限提问），也能把话发回电脑上的会话。真相源只有一份：会话、工具、文件、CLI 登录状态、供应商密钥都留在电脑上，电脑必须开着。手机不保存任何 CLI 登录凭据或供应商 API Key，不自己跑 agent，不自己连模型。

局域网之外怎么连（用户自备 Tailscale / WireGuard / Cloudflare Tunnel / frp 等通道，契约 `mobileCp.setAdvertisedHost`）：见 [手机连接的远程可达](../features/mobile-control-reachability.md)。

## 默认关闭：`mobileCp.allowPhone`

- 开关写在 `userData/settings.json` 的 `mobileCp.allowPhone`，与 `internal/core/settings.Store` 同一个文件（`Store` 写回时保留未知键，`mobilecp.SettingsStore` 写回时保留其他键，格式一致：缩进 + 结尾换行）。
- 缺键、文件不存在、解析失败、值不是字面量 `true` 都按**关闭**处理。设置文件被写坏时宁可关着。
- 读开关不会创建或改写 `settings.json`。

## 监听地址与认证

| 开关       | 监听                                 | 谁能连                                                                                  |
| ---------- | ------------------------------------ | --------------------------------------------------------------------------------------- |
| 关（默认） | `127.0.0.1`（`tcp4`）                | 只有本机。没有可用方法：`pair.complete` / `pair.offer` 回 `FORBIDDEN`，其余要设备 token |
| 开         | `0.0.0.0`（`tcp4`，不额外覆盖 IPv6） | 局域网里任何能连到的人，但**每个连接都必须认证**：配对密钥，或设备 token                |

- 不存在「只听局域网、不认证」的形态，也不存在「URL 里藏个秘密当密码」的形态：地址本身不是凭据，连接必须先过握手校验。
- 两种监听都只说 TLS（HTTPS + 明文 WebSocket 都没有，见下面的「TLS 与证书固定」）：0.0.0.0 上没有任何明文 HTTP 口，TLS 起不来就不监听，**不回退到明文**。
- 握手（升级成 WebSocket 之前）就挡掉：必须带子协议 `mobilecp.v1`；`Origin` 非空一律 403（手机 App 不带 Origin，带了就是浏览器里的网页，哪怕 token 有效；网页永远拿不到设备凭据与配对密钥）；`Host` 必须是 IP 字面量或 `localhost`（挡 DNS 重绑定）；带 token 的连接再逐个定长比对设备记录与钥匙串。
- `Origin` 的两种形态：空的（手机 App、命令行与测试）照常放行，认证仍由 token / 配对密钥决定；非空的（浏览器一定会带）一律拒绝。见下面的「`Origin`」一节。
- 普通 HTTP 请求（不是 WebSocket 升级）一律 404：没有页面、没有 `/cert.pem`、没有 CSP 之类只为页面服务的头。
- 切换开关 = 换绑监听地址并**断开所有活连接**（只关监听不会断开已升级的 WebSocket）。设备记录与钥匙串里的 token 保留：重新打开后手机直接用原 token 连回来，不用重新配对。换绑尽量保持同一个端口（有重试），配过对的手机不会因为开关切换就找不到电脑。
- 控制面进程退出（`OnShutdown` / `defer Stop`）时断开所有手机并关监听。控制服务不依赖任何窗口或契约 token：窗口都关了也不影响它。
  - 关窗口不会停控制服务，也不会停正在跑的 agent：关掉桌面角色窗口 = 收起桌面角色（持久化 `showMascot=false`，主界面不可见时打开它），不再退出应用（早先的版本里关桌面角色窗口会让整个进程退出）。只有主界面 + `closeMain=quit`、托盘「退出」或「关闭应用」才退出。退出决策由 `apps/desktop-go/internal/shell/closepolicy` 给出（有单测），窗口关闭事件本身不做任何鉴权或隐藏入口。

## 配对

- 设置页「配对新手机」生成一条链接：`nomi-phone://pair#<base64url(JSON)>`，JSON 是 `{v, host, port, secret, hostname, tls: {spkiSha256}}`。分片（fragment）不会发给任何服务器，也不进 Referer。
- 密钥 16 字节随机（hex），**一次性、5 分钟有效**。成功用掉一次即作废；重新生成会立刻作废上一条；猜错一次也会作废当前这一条（同一时间只允许一个「正在配对的手机」）。
- `tls.spkiSha256` 是控制服务证书公钥的固定值（见「TLS 与证书固定」）。它**不是**口令：可以公开，`mobileCp.state` 里同样的 `tlsPin` 也是公共信息（设置页显示给用户核对）。分片之外不另发固定值。
- 整条链接按**口令**对待：只交给设置页显示 / 编码成二维码，不写日志、不进诊断、不推送给任何订阅者、不出现在 `State()` 里。内存里只留密钥的 SHA-256。
- 配对走控制端口上的一次性连接：未认证时只允许 `pair.complete`（配对链接）和 `pair.offer`（短码）。`pair.complete` 在密钥匹配后立即回设备凭据并断开，手机随后用 token 重新连。
- 开关关闭、切换、控制面未监听时不能生成配对链接或短码；进行中的配对链接 / 短码在开关变化时作废。

### 短码配对（补充，不是替代）

短码给「手机和电脑在同一局域网、但不方便扫码或互传链接」的场合用。它**不能**单独授权。

- 设置页「显示短码」调用契约 `mobileCp.shortCode`，返回一组 8 位短码（字母表去掉 0/O/1/I/L，显示成 `XXXX-XXXX`），**5 分钟有效**。短码按口令对待：只在这一次结果里出现，不写日志、不进诊断、不进 `State()` / `mobileCp.changed`（状态里只有 `shortCodeOpen` / `shortCodeSecs`，以及待确认手机的 `pendingPair.{id,name}`）。
- 同一时间最多一组短码、一个待确认请求。重新生成或「收起短码」会作废上一组，并取消还在等待的 `pair.offer`。同一组短码最多猜错 **5** 次，之后作废，需重新生成。格式不对（长度或字符不在字母表里）回 `BAD_INPUT`，不记失败次数。
- 手机在「输入短码」里提交后，通过 mDNS（`_nomimobilecp._tcp`，广告里的是**公开**的 TLS 公钥指纹、地址和电脑名）找到电脑，按该指纹固定证书，再调 `pair.offer {code, name}`。匹配成功也**不签发令牌**：电脑设置页出现「有手机正在请求配对」，必须由电脑用户点「确认这台设备」（`mobileCp.confirmPair`）之后，令牌才写回那条还在等待的连接；点「拒绝」（`mobileCp.rejectPair`）则不发令牌并作废短码。手机断开、短码过期或取消时同样不签发。
- 短码配对**不能走中继**（与 `pair.complete` 相同：`FORBIDDEN`）。因为短码里没有 host/port/pin，离开局域网、或关掉「在局域网里被发现」、或组播被拦时，手机会找不到电脑——这时仍用原来的 `nomi-phone://pair#` 链接 / 二维码（链接里带着地址与证书指纹，适用于自建通道）。
- 现有深链接配对保留，短码是补充。手机只保存设备 token 与中继密钥，不把 CLI / 供应商 token 同步到手机。

## TLS 与证书固定

设计见 `tls.go`，用户可见说明见 [隐私与安全「手机连接」](../features/privacy-security.md#手机连接可选默认关)。

- **只用 TLS**：控制端口在监听上就包了 TLS（`tls.NewListener`，TLS 1.2 起），连接的第一个字节必须是 ClientHello，明文 HTTP / `ws://` 在握手前就被拒。开关关着的回环监听也一样。**不做「TLS 失败就退回明文」**。
- **长期密钥、可换证书**：私钥第一次运行时生成（ECDSA P-256）在 `userData/mobile-control/tls/key.pem`（0600），之后每次复用；自签证书（5 年）的 SAN 是 127.0.0.1、localhost 与当前局域网 IPv4。局域网地址变了就用**同一把密钥**重签，写 `cert.pem` 并记下 `cert.sans.json`。
- **固定的是公钥**：配对载荷 `tls.spkiSha256`、`hello.tls.spkiSha256`、`State().TLSPin`（契约 `mobileCp.state.tlsPin`）都是 SHA-256(SubjectPublicKeyInfo) 的小写 hex。重签证书（换 SAN / 有效期 / 地址）公钥不变，**固定值不变**，已配对的手机照常连；只有换密钥（`key.pem` 丢了 / 坏了只能重新生成）才会变，那时手机侧会看到固定值与 `hello` 不一致，应当重新配对。
- **不提供证书下载**：手机 App 只按配对链接里的固定值校验证书（不信任系统根证书，也不需要用户把证书装进手机），所以控制服务不经网络提供证书文件，状态里也没有证书下载地址。
- **谁能固定**：手机 App（`apps/mobile/lib/core/transport.dart`：`SecurityContext(withTrustedRoots: false)` + 握手回调里比 SPKI）与 Go 测试 / 命令行（`PinnedTLSConfig`）在拨号的地方按固定值校验证书，对不上直接失败（`PIN_MISMATCH`）。没有固定值的配对链接，App 拒绝配对。App 把固定值与设备 token 一起只存在系统钥匙串里；`hello` 里的固定值与保存的不一样时提示重新配对，不放宽。
- 没有 HTTP 回退，也没有公网隧道 / 中转（ngrok 等）：阶段 1 只走局域网。

## 设备凭据

- 成功后发 `nomi-dev-<64 位 hex>` 设备 token。**token 明文只存 OS 钥匙串**（`go-keyring`，服务名 `hostports.GoProductName`，账号 `mobile-control-device:<id>`）。
- `userData/mobile-control/devices.json`（0600，原子写）只放元信息：`id`、名称、创建 / 最后出现时间，以及 token 与配对密钥的 SHA-256 指纹（用于定长比对与审计，不含可用的明文）。设备名只做显示：去控制字符、压空白、限长。
- 钥匙串写不进去就不发凭据（失败关闭）。撤销设备 = 删元信息 + 删钥匙串条目 + 断开该设备的活连接；之后再拿这个 token 连一律 401。
- **撤销范围**：电脑是唯一能撤销任意设备的一方（设置 → 隐私与权限 → 手机，契约 `mobileCp.revokeDevice` → `Service.RevokeDevice`）。手机上的设备 token **只能撤销它自己**（`devices.revoke` 的 `id` 必须等于这条连接认证到的设备 id）；撤销别的设备（不管那个 id 有没有配对过）一律 `FORBIDDEN`，不透露对方是否存在。一台手机因此不能把别的手机踢下线。
- `devices.list` 对手机仍列出全部已配对的手机，但只有名字与时间（`id` / `name` / `createdAt` / `lastSeenAt`），没有 token、没有指纹；手机 App 把「这台」标出来。
- 开发构建（`nomi_dev`）的钥匙串服务名是 `Nomi Dev`，与正式版 `Nomi` 分开，避免开发实例与正式版共用设备凭据。

## 协议 `mobilecp.v1`（受限门面，不是界面契约）

- 独立的 WebSocket 子协议 `mobilecp.v1`，JSON 行 RPC：`{id, method, params}` → `{id, result}` 或 `{id, error:{code, message}}`，帧带 `v: 1`。错误码：`BAD_INPUT` / `UNAUTHORIZED` / `FORBIDDEN` / `NOT_FOUND` / `UNAVAILABLE` / `INTERNAL`。
- 这是**白名单门面**，不是 `internal/contract` 的界面契约：桌面契约的过程不会转发到手机上（`meta.version`、`gateway.state`、`startup.set`、`conversations.runtimeSend`、`theme.set` 等在这里都是 `NOT_FOUND`）。契约 WebSocket 继续保持只听回环、只认每窗口一次性 token，`internal/contract/websocket.go` 不为此放宽。
- `hello`（自报协议版本、设备、电脑名、可用方法与能力）、`pair.complete`、`devices.list`、`devices.revoke`（只能撤自己：别的 id 回 `FORBIDDEN`，见上一节「撤销范围」；成功回 `{revoked: true}`，随后这条连接被断开）。
- 文件传输（只走**已经鉴权**的连接，局域网或用户自己的中继 / 自建通道都可以，前提是这条连接已经鉴权）：`files.info`、`files.put.start` / `files.put.chunk` / `files.put.finish` / `files.put.cancel`、`files.list`、`files.get.chunk`。单文件上限 25 MiB（26,214,400 字节），与桌面图片 / 语音附件同一档；超过回 `BAD_INPUT`，不截断。因帧上限 256 KiB，内容按块（默认 64 KiB 原始字节，base64）顺序传送；进度就是服务端已接收 / 已读出的字节。上传在 `files.put.finish` 成功后才从临时文件改名落到用户文档下的 `Nomi Mobile/From Phone`（未完成或校验失败会删临时文件，不当成已送达）。电脑要发给手机的文件放在 `Nomi Mobile/To Phone`，由手机发起 `files.list` / `files.get.chunk` 拉取。文件名会去掉路径分隔与 `..`，并做根目录校验，防止目录穿越。文件与元数据不经过 Nomi / 厂商服务器，也不走网盘或对象存储。未鉴权连接调用这些方法回 `UNAUTHORIZED`。
- 任务同步**不另开一套协议**：手机在已鉴权连接上编排已有的 `sessions.list` / `sessions.history` 与（用户勾选后的）`files.list` / `files.get.chunk`。控制仍走现有过程与事件，不用文件同步当 RPC。这是电脑 → 本机的快照（任务状态与结果摘要、最近会话记录、勾选的 To Phone 文件），不是完整离线副本：历史最多 200 条、本地最多缓存 30 段、图片不传输，离线不能继续跑 agent。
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

mDNS 发现、隧道、中继、推送通知都不在阶段 1。手机只用配对链接里的地址连接；`hello` 里的电脑名只用于显示「哪台电脑」。（之后的阶段都已加上，见下文。）

## 客户端

手机端只有一个客户端：Flutter 写的原生 App（`apps/mobile`，见文末「Flutter 手机 App」）。最早用来证明协议的 PWA（由控制服务在自己的 HTTPS 来源上提供的网页）因为在手机上不够流畅，已经整个删掉；之前基于 WebView 的原生外壳也删了。内核侧仍然不为任何单一平台设计：协议、认证、配对载荷都与客户端形态无关。

- 手机只留两样东西：设备 token 与连接信息（host / port、token、设备与电脑名字、配对时间、`tlsPin`、中继钥匙），只在系统钥匙串里；不存配对密钥、不存供应商 Key。界面缓存只是「上次看到的样子」，断线时只读。
- 设备页只提供「撤销这台」：别的已配对设备照常列出（名字与上次连接时间），但写着去电脑上撤销。这和协议上的范围一致——手机不能撤别人。

## `Origin`

`serveWS` 在升级成 WebSocket 之前看 `Origin`：

- 空 `Origin`：放行（手机 App、命令行与测试）。认证仍靠设备 token 或一次性配对密钥。
- 非空 `Origin`：一律 403，哪怕 token 有效、哪怕写的就是控制服务自己的地址。控制服务不提供网页，没有任何网页来源需要放行；偷到 token 的网页也连不进来。

实现与测试：`service.go` 的 `serveWS`，`mobilecp_test.go` 的 `TestBrowserOriginsRejected` / `TestNoBrowserPages` / `TestUpgradeRequiresSubprotocolAndRejectsBrowserOrigins`。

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

手机端的 Flutter App 见文末；推送与自建通道见后面几节。已做：背景驻留 —— 关闭桌面角色（mascot）窗口不再退出进程，只收起桌面角色，控制服务与正在跑的 agent 继续运行（`internal/shell/closepolicy`，见上文「默认关闭」一节）。

## mDNS（仅已配对发现，可选）

- 服务类型 `_nomimobilecp._tcp.local.`，实例名 = 电脑名。只有在「允许手机连接」开着、`mobileCp.discoverable` 没关（缺键 = 开，显式 `false` = 关；契约 `mobileCp.setDiscoverable`）、控制服务确实在局域网上监听且没停的时候才广告；任何一条不满足就立刻撤回。实现见 `internal/core/app/mobilecp/discovery.go`（`github.com/libp2p/zeroconf/v2`）。
- TXT 只有公开信息：`role`、`proto=1`、非秘密实例 id、地址提示、电脑名、TLS 公钥固定值（配对链接里本来就有）。没有配对密钥、设备 token、私钥。
- 广告不是凭据：看到广告连不上（照样要设备 token），也不能省掉配对（新手机仍然要扫 / 粘配对链接）。已配对的手机只用它在电脑换了 IP / 端口后刷新 host:port，然后用保存的 token + 公钥固定值重连；固定值对不上就拒绝，不因为 mDNS 而信任新地址。
- 手机 App 用 `multicast_dns` 查找（`apps/mobile/lib/core/discovery.dart`），只接受 TXT 里 `role` / `proto` 对得上、固定值与保存的一样的候选；Android 查找期间持有 MulticastLock。

## 手机 App 内的实时提示与离线文案

- App 内提示，不是系统通知，也不申请通知权限（系统推送见三期）。来源只有已经订阅的 `mobilecp.v1` 事件流（下面是 App 界面要遵守的规则）。
- 规则：某张审批卡（`session.approval`）按卡片 id 只提示一次；`session.update` 从 running / waitingApproval 回到 idle 时提示「这一轮结束了」；`session.error` 提示出错。只在流活着且在线时提示：断线后补回来的旧事件不当作「刚刚」，也不显示「还在跑」。只有手机订阅着的会话才会提示（列表里没订阅的会话不会）。
- 离线 / 连接中的横幅与连接说明统一写明：电脑可能已经休眠、断网或关机；会话、工具与 agent 都在电脑上，不在云端运行；断线时手机只能看缓存（只读）。

## 可选中继（三期）：端到端加密

三期加一个**可选中继**：用户在任意地方自托管，本地网络连不上时，桌面与手机经它转发字节。中继只是转发管道，**默认关闭**，**不存任何东西**，**永远不是真相源**。电脑必须在线（休眠 / 断网 / 关机 = 连不上）；会话、工具、agent 仍在电脑上跑，手机经中继看到的还是同一套 `mobilecp.v1`（解密后一字节不变）。

加密层：Go `internal/core/app/mobilecp/relaycrypto` 与手机 App 的 Dart `apps/mobile/lib/core/relay_crypto.dart`，两边用同一份测试向量（`relaycrypto/testdata/vectors.json`）互相校验。`Session` 的 Seal / Open 都串行执行（Go 用互斥锁，Dart 用 Future 链），并发解同一帧也只有一次能通过。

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

- Go：`apps/desktop-go/internal/core/app/mobilecp/relaycrypto`（`relaycrypto.go`，只用标准库：`crypto/hkdf`、`crypto/aes`、`crypto/cipher`、`crypto/sha256`、`crypto/rand`）。API：`NewRelayKey`、`Derive`、`NewHandshake`、`ParseHandshake`、`NewSession` → `Session.Seal` / `Session.Open`；错误是 sentinel `ErrReplay` / `ErrBadFrame` / `ErrAuth`（`ErrKey`）。
- Dart：`apps/mobile/lib/core/relay_crypto.dart`（`package:cryptography` 的纯 Dart 实现：HKDF-SHA256、AES-256-GCM）。`deriveRelayIds`、`newHandshake`、`parseHandshake`、`RelaySession.create` → `seal` / `open`，错误码 `BAD_FRAME` / `AUTH` / `REPLAY` / `KEY`。
- 共享测试向量 `relaycrypto/testdata/vectors.json`：固定 `relayKey`、两边盐、预期的 `mailboxId` / `relayAuth`，以及两个方向 counter 0..2 的整帧。Go 测试校验该文件（`go test ... -run Vectors -update` 重新生成），`apps/mobile/test/relay_crypto_test.dart` 用同一份文件验证 Dart 封出的帧与 Go 逐字节相同、能解开 Go 的帧；Go 测试 `TestVectorsInteropDart` 反过来跑这个 Dart 测试（没装 Dart 时跳过）。

## Flutter 手机 App（原生渲染）

桌面自带的手机网页（PWA）在手机上不够流畅，iOS / Android 端改用 Flutter 重写（`apps/mobile`），界面原生渲染，不套 WebView。协议不变（`mobilecp.v1`、中继 v1），Dart 重新实现客户端。桌面端控制服务里的 PWA 已经删掉（2026-11-29 用户决定），手机以后只用这个 App 连电脑。

### 界面调研（2026-11）

2026-11-29 第二轮（用户反馈「样式非常难看」）：在第一轮之外对照了 ChatGPT（iOS / Android）、Claude、Telegram、Linear、GitHub Mobile、Apple 信息与设置。共同点是：中性灰阶打底、只有一个强调色、正文 15–17pt 行高约 1.5、列表行 56–72pt、分隔线极细且从文字起、阴影只给浮起的东西、圆角大而统一、输入框是胶囊。下表是逐个结论，视觉规范见下一节。

| 产品                                 | 结构                                                                                | 可借鉴                                                                                   | 不照搬                                                     |
| ------------------------------------ | ----------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- | ---------------------------------------------------------- |
| Claude（Code 标签 + Remote Control） | 会话列表 → 会话；在线的本机会话带电脑图标和绿点                                     | 远程会话就是普通会话，状态用一个小圆点；权限请求一直挂着等你回答；推送只说「需要你决定」 | 聊天、项目、模型选择等一级入口（我们只有一台电脑上的会话） |
| ChatGPT                              | 单栈：抽屉里是历史，主区是一条对话，底部是输入框                                    | 对话流里用户消息靠右浅底、助手消息无气泡全宽；流式时只追加文字，不跳动                   | 抽屉（会话少、切换靠返回就够）                             |
| Cursor（iOS）                        | 仓库优先的列表 → 任务；底部输入框直接发起                                           | 缓存优先：先显示本地缓存再同步；完成 / 需要输入时推送；明说「不是 IDE」                  | 仓库 / 分支选择、PR 审阅（不在我们范围）                   |
| GitHub Mobile                        | 底部 4–5 个标签；会话列表按状态筛选，可停止会话                                     | 状态筛选、停止按钮放在会话里而不是列表上                                                 | 底部标签栏（我们的一级目的地只有一个）                     |
| Termius                              | 底部标签：Vault / Connections / Profile；连接状态 working / waiting / done / failed | 连接状态的四态用词与「一眼看出在等你」                                                   | 终端、键盘扩展（手机不是第二个终端）                       |
| Telegram                             | 会话列表：头像 + 标题 + 一行摘要 + 右上时间，分隔线从文字起；顶栏一行连接状态       | 72pt 行高、头像角上的状态点、「连接中…」只占标题下一行                                   | 未读数气泡、彩色头像（我们用中性底 + 一个状态点）          |
| Linear（移动端）                     | 深浅两套中性灰 + 一个靛紫强调色；分组列表；骨架屏                                   | 克制配色、一个强调色、加载时用骨架而不是转圈                                             | 密集的属性标签                                             |
| Apple 信息 / 设置                    | 胶囊输入框、右侧圆形发送；设置为分组圆角卡片 + 内缩分隔线 + 节脚注                  | 输入框与发送 / 停止的形态；设置页的分组、脚注说明后果、危险操作红字单列一组              | iOS 专属控件外观（Android 上保持同一套 token）             |

### 界面原则

1. **底部四栏：会话 / 工作台 / Agents / 设置。** 原先是「单栈、不要底部导航」；2026-11-29 先按 12 屏设计稿做成「首页 / 任务 / 我的」三栏；2026-11-30 按 v2 设计稿改成四栏。会话详情、设备详情、文件传输、任务同步等二级页全屏推入（不带底栏）。欢迎页只给从没配对过的人看，被撤销 / 忘记后直接进配对步骤。
2. **状态先于内容。** 顶栏一行写清连接：直连（局域网 / 你的通道 / 本机）、中继、离线（并说明电脑要开着）。会话行只有标题、一行状态和时间；在等你批准的会话排前面、带强调色圆点。
3. **桌面同款黑白主题 + 一个强调色。** 用桌面默认的 `light`（白底黑字，日落橙点缀）和 `dark`（中性深灰、白色文字，日落橙点缀），纯色底，没有渐变和光带。强调色只用在：在等你的提示、选中态、主按钮（开始使用、开始同步、批准）、发送。绿色只表示在线。错误用文字 + 浅底提示条。跟随系统时取 light / dark。
4. **常用操作一步到。** 列表里点一下进会话；会话里批准 / 拒绝、发消息、停止都在屏幕下半部一下点到；扫码配对在空状态页中间。
5. **审批卡钉在输入框上方。** 一张卡一件事：工具名 + 一行摘要 + 两个等宽按钮（「拒绝」描边、「批准」实心强调色）；计划类卡片只给「拒绝」并说明要在电脑上批准。多张卡时显示「还有 n 张」，一次只答一张。
6. **会话流像阅读。** 用户消息靠右、浅底圆角；助手消息全宽、无气泡；工具 / 系统消息一行小号灰字。流式中的那一条只重绘它自己，末尾一个细光标；新内容到来时只有贴底才自动跟随，往上翻时出「回到最新」。
7. **卡片分层、不画硬边。** 内容放在白色大圆角卡片上（圆角 20），用桌面的中性阴影（shadow-md）浮起，不画边框；卡内多行用 0.5pt 分隔线。留白按 4 / 8 网格；字号只用下面字号表里的几档。后端没有的能力照稿画出入口，但统一置灰或进「即将支持」页，不编数据。
8. **流畅优先。** 列表与会话流都用懒加载的虚拟列表；流式增量只更新单条消息；过场用系统默认的页面转场，不加自定义动画；缓存优先，先画缓存再同步。
9. **中英双语。** 跟随系统语言，设置里可改；文案短，动词开头。

### 视觉规范（2026-11-29，按用户设计稿；同日改用桌面 light / dark 配色）

第二轮（靛紫 + 中性灰）之后，用户给了一份 12 屏的暖色设计稿并要求「按照这个做一个版本」，下面是第三版规范。token 仍全部在 `lib/ui/theme.dart`（`NomiColors` / `NomiType` 两个 `ThemeExtension` + `Space` / `Radii` / `Motion` / `IconSizes` / `Sizes`），页面只用 token（扫码取景框的黑底白框例外）。

- 颜色（2026-11-29 用户要求改用桌面 light / dark，不再用暖色稿）：token 取自 `packages/ui/src/tokens.css` 的 `[data-theme='light']` / `[data-theme='dark']`，对应关系写在 `NomiColors` 的注释里。主要色（浅 / 深）：
  - 页面底 `#faf9f6` / `#141414`（纯色），卡片 `#ffffff` / `#1f1f1f`，浅底块 `#f2f0eb` / `#262626`，代码与工具输出 `#f7f5f1` / `#171717`；
  - 文字 `#211d19` / `#f2f2f2`，次要 `#625951` / `#bdbdbd`，三级 `#685e55` / `#9e9e9e`；边框 `#e5e0d7` / `#2e2e2e`，分隔线 `#efebe4` / `#262626`；
  - 用户气泡 `--cd-color-user-msg` `#f7e6de` / `#262626`；强调色 `#9d3f29` / `#f08a5d`，强调文字与链接 `#9d3f29` / `#ffa47e`，浅强调底 10% / 14%；
  - 成功 `#24684c` / `#6cc59a`，警告 `#7c4a00` / `#e5b567`，危险 `#a33130` / `#f29a8e`。
- 卡片：白色（深色 `#1f1f1f`）、圆角 20，不画边框；阴影用桌面 shadow-md 的中性黑（一层贴近、一层宽而淡，按手机尺寸略收）；分组卡里的行用 0.5pt 分隔线，从文字起。推广卡、指南卡也是纯色卡片，不加强调色渐变。
- 按钮：主按钮是桌面 primary：浅色 `#9d3f29` 白字，深色 `#f08a5d` 配 `#241711` 字；纯色，不带渐变和光晕。用于「开始使用 →」「扫码配对」「开始同步」「批准」；描边胶囊用于「拒绝」「撤销本机」。提示条用文字色底、页面底色字。
- 顶栏：会话 / 工作台是设备胶囊 + 标题，二级页左边返回箭头 + 标题；用当前浅 / 深色纯色底，不做杏色渐变。底部导航四栏（会话、工作台、Agents、设置），选中用强调色、未选灰，卡片色圆角底板。
- 代码高亮：和桌面 `.hljs-*` 一样直接用主题 token：注释用次要色斜体，关键字用强调文字色，字符串 / 标题用成功色，数字 / 内建用警告色，删除用危险色。所以高亮跟着 light / dark 走。
- 字号与间距沿用上一版：display 30、title 22、headline 17、body 16 / 1.55、callout 15、subhead 14、footnote 13、caption 12；4 / 8 网格，页边距 16；圆角 6 / 10 / 14 / 20 / 26 / 胶囊。中文回退 iOS `PingFang SC`、Android `Noto Sans SC`。
- 图标：Material rounded 线性图标，强调处用强调色、放在浅强调底圆角方块里。Logo 用官方 N 标 + 字标（`docs/brand`）。Agent 图标和桌面同一套（LobeHub 静态 SVG，MIT，映射同 `packages/ui/src/brand/endpointGlyphs.ts`）：Claude Code、Codex（彩色）、Gemini（彩色星形，不用 Google G）、Grok（单色，跟随文字色），放在 44pt 浅色圆角方块里；Nomi 自己是奶油底 `#FCEFE1` 上的官方 N 标；未知 Agent 用通用图标，不用字母砖、不编造第三方商标。笔记本、手机插图用代码画，不用照片。
- 应用图标（2026-11-29）：默认变体 B · ink，与桌面一致。iOS 是满版不透明方图（系统切圆角）；Android 是 adaptive icon（ink 渐变背景 + N 与星前景，整个图形在 66dp 安全圆内）加传统 mipmap。生成脚本 `scripts/brand/build-mobile-icons.py`。
- 启动动画（2026-11-30）：系统启动屏与 Flutter 首帧都是官方奶油 / 墨色底板（`#FCEFE1` / `#33291F`）+ 居中 N 标，随后约 1.5 秒播官方半身立绘与英文字标入场（关闭动画时只显示静态锁紧构图）。右上角「跳过」可立刻结束动画；配对与提醒深链接同样立刻结束。应用内主题色不变。
- 插画：`apps/mobile/assets/placeholder/` 下是从设计稿裁出的占位图（欢迎页大图、三个小人物、头像），自带桃色底（是插画本身的颜色，不随主题改），用圆形 / 圆角裁切或边缘羽化融进页面；正式发布前换成正式稿。
- 诺米形象（2026-11-29 用户决定，和 Agent 一样默认不展示）：人物插画默认只出现在首次使用的欢迎页。其他页面默认不画人物：工作台 / 会话列表不放问候气泡与小人物；Agents 推广卡、设备指南卡用橙色 / 白色图标方块代替；「即将支持」页和空状态用图标；设置页用户卡的头像是强调色圆底首字母（取本机名称首字母）。「通用设置 → 外观 → 显示诺米形象」可以打开，默认关闭，存在普通偏好文件里（不进钥匙串），打开后恢复上面所有插画。Logo（波浪 N）不算人物形象，照常显示。
- 动效：120 / 200 / 320ms，easeOutCubic；页面转场用平台默认。
- 「即将支持」：远程协助（入口只打开选择设备抽屉）、查看屏幕、CPU / 内存 / 网络指标、通知设置。入口照稿画，点进去是「即将支持」页，或入口本身置灰并标注；指标显示「—」。文件传输与任务同步已接通（见上文协议），不再标「即将支持」。多台已配对电脑可在本机保存并切换（同一时间只连一台）。

### 实现现状

- `lib/core`（纯 Dart，可 `dart run`）：只认 `nomi-phone://pair#…` 配对链接（没有固定值的链接拒绝）；直连 wss 只信固定的 SPKI（不信系统根证书）；mDNS 找回已配对的电脑；可选中继（HKDF + AES-256-GCM，首条 `relay.auth`，发送严格有序）；回退顺序「保存的地址 → mDNS 同指纹候选 → 中继」；断线退避 1s 翻倍到 30s 加抖动；打开会话先拉历史再按水位订阅，期间事件缓冲、按 `seq` 合并去重；被吊销就清凭据回到配对页。状态管理不用第三方库（一个小的监听器类），核心因此能脱离 Flutter 跑集成测试。
- `lib/platform`：凭据只进系统钥匙串（iOS「首次解锁后、仅本机」、不同步；Android Keystore，关闭备份与换机迁移；iOS 删 App 后残留的钥匙串项在首次安装时清掉）；缓存放系统缓存目录（不进备份），原子写，只留最近 30 个会话，本地回显不落盘。
- 界面（`lib/ui`）：按上面 9 条原则与视觉规范实现（2026-11-29 第三版按用户设计稿重做）。欢迎页 → 配对；配对后底栏是四栏：会话、工作台、Agents、设置（2026-11-30 按 v2 设计稿对齐信息架构与排版，主题色冻结为已落地的桌面 light / dark，不采用设计稿焦糖 / 杏色渐变）。会话页顶栏是设备胶囊（在线点、电脑名，打开「选择设备」抽屉）、「当前设备的对话记录」和「新建会话」入口（协议尚不支持从手机建会话，标即将支持）；「置顶重点」列出进行中 / 待确认的会话（协议没有置顶字段，用运行中与待确认近似），「最近时间流」是其余会话。选择设备抽屉文案为「切换当前工作空间关联的主机」，只列出这台手机已配对的真实电脑，只能选在线设备；离线只展示不可切；不把设计稿里的示例设备名写成已配对设备。手机本地可保存并切换多台已配对电脑（同一时间只连一台）；离线的只能查看不能切；撤销只去掉本机在当前电脑上的令牌。无法同时在线连接两台电脑。工作台是设备胶囊、「移动工作空间」、Agents 总览卡（运行中 / 待确认数字 + 按已完成占比计算的环形进度，点进 Agents 页）、最近会话、快捷操作三宫格（文件传输、远程协助、任务同步）。「远程协助」只打开选择设备抽屉，不做远程桌面、看屏幕或远程解锁。Agents 页是四态滑动筛选「全部 / 运行中 / 待确认 / 已完成」，待确认可进入对应会话 / 审批。文件传输页走已鉴权的 `files.*`：发送/接收滑动切换、选取文件或照片、真实进度，成功后切「已送达」并记入最近传输；电脑落盘在用户文档 `Nomi Mobile/From Phone` 与 `To Phone`，手机收到的文件在应用文档 `Nomi/From Computer`（iOS 可通过文件 App 看见）。超 25 MiB 会明确报错，不截断。任务同步是电脑 → 本机的快照，不是把手机变成云端会话客户端：勾选「当前任务」会拉 `sessions.list` 的状态/待确认数，并借 `sessions.history` 取最近一条结果摘要；勾选「会话记录」把最近会话写入本地缓存（最多 30 段，与缓存上限一致；每段最多 200 条，`more` 表示电脑上还有更早的；图片只有数量、没有字节）。勾选「文件与素材」只传输用户在电脑「To Phone」里明确勾选的文件，复用已有 `files.*` 通道，不另建传输栈，也不把文件同步当作发指令的 RPC。离线不能当完整副本继续跑任务。成功后记下上次同步时间，按钮按设计稿走「旋转加载 → 对勾 → 复原」，并尊重减少动态效果。设置页是「此手机的连接与偏好」：外观三选（浅色 / 深色 / 跟随系统）可即时切换；「连接的电脑」（管理配对）；「任务提醒」（请求确认与运行完成，默认关；打开后点开电脑经可选 ntfy 发来的提醒会进入需要你处理的会话。通知正文只有固定提示，Click 是不含会话 id 的通用深链接 `nomi-phone://needs-you` / `nomi-phone://open`。实际发推送仍由电脑设置里的可选 ntfy 控制）；「显示诺米形象」默认关，欢迎页仍展示英雄图。动效沿用设计稿曲线（`--ease-spring` / `--ease-fluid` / `--ease-press`、按下 `scale(0.965)`、滑动胶囊、输入三点呼吸态），并尊重系统减少动态效果。设备胶囊和设置里标明当前通路（局域网 / 自建通道 / 本机 / 中继），依据 hello.reachability 与当前 route，不写死「直连 · 局域网」。切到后台会断开连接并停止重试，回到前台按「直连 → 发现 → 中继」重新连接。已在中继上保持前台时，不会在会话中途自动探测并切回局域网（新的一次 connect 仍会优先直连）。状态行常驻会话标题下方；会话流仍是倒序虚拟列表，流式输出只重绘那一条，离开底部出现「回到最新」，往上翻时新消息不会把正在看的内容顶走；流式开始前显示三点呼吸态；输入框占位「继续这段会话···」。会话 Markdown 对齐桌面 Agents 会话（GFM 表格 / 任务列表 / 删除线 / 字面链接，标题降一级，不渲染原始 HTML，链接与图片协议白名单同桌面，代码块语言名 + 复制 + 与桌面同一语言集的高亮，流式按桌面规则分块、未闭合围栏不高亮；用户气泡原文不变只有链接可点；Mermaid 与引用 `[n]` 按源码 / 原文显示）；工具调用一行、点开看输出；审批卡固定在输入框上方，计划只能拒绝；胶囊输入框，发送 / 停止切换。离线时输入与审批都不可用、只看缓存；配对支持扫码、粘贴、深链接；中英文文案集中在 `strings.dart`，语言可跟随系统或手动选。
- 测试：`flutter test`（共用加密向量、链接与证书指纹、客户端状态机、存储、界面 widget 测试；主要界面另有截图测试，按需渲染 PNG）；Go 侧 `TestDartClientEndToEnd` 用真实控制服务与中继跑 Dart 客户端（按设置页那条真实链接配对、直连批准、错指纹被拒、离开局域网后经中继连回、实时事件、拒绝）；`TestVectorsInteropDart` 跑 Dart 的向量测试。没装 Dart 时这两个 Go 测试跳过。
