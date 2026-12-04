# mobilecp-relay：可选的 Nomi 自托管中继

> 英文摘要见文末 [In English](#in-english)。

`mobilecp-relay` 是手机控制面（mobilecp）的**可选中继**：本地局域网连不上电脑时，电脑与手机各自连到它，
它把**已经端到端加密**的 WebSocket 二进制帧在两边之间原样转发。

- **可选，默认关闭**：不搭它，局域网直连、mDNS 发现、自建隧道照样用。只有你明确开启、并且自己搭了中继，手机连接才会走它。
- **自托管**：部署在你自己控制的机器上。Nomi **不运营任何公共中继**，也不会要求你使用中继。
- **不是必需品**：没有它也能用；它挂了、没了，只是「连不上」，不会丢任何内容。
- **只是一根管道**：不存任何帧，不落盘，不做真相源；**电脑必须保持在线**（休眠 / 断网 / 关机 = 连不上），会话、工具、agent 始终在电脑上跑。

## 中继能看到什么、看不到什么

它能看见的：

- **邮箱 id**（`mailboxId`，22 个字符）—— 它靠这个把电脑和手机放进同一个邮箱；
- **relay 凭据**（`relayAuth`，43 个字符）—— 加入邮箱的能力，是从 `relayKey` 单向派生出来的，推不出 `relayKey`；
- **帧大小**（密文长度，近似于明文长度）、**收发方向**、**时间**、**连接的两端 IP 与端口**、连接频率与时长；
- 访问口令（如果你给中继设了）：它当然知道自己的口令。

它看不到的：

- **`relayKey`** —— 加解密在中继之外的桌面与手机里做，这个程序不收、不存、也没有地方传给它；
- **设备 token**；
- **任何 `mobilecp.v1` 明文** —— 会话、命令、审批、文件内容都在密文里（AES-256-GCM，AAD 绑住邮箱与方向）。

它**不能读**，也**不能伪造**：改过的帧、别的 `relayKey` 封的帧、重放的帧都会被两端拒绝。恶意中继能做的只有丢弃、延迟、重排（表现为「连不上 / 很慢」），这些两端都有对应的错误处理。

## 它不存东西

- 进程内只有内存里的邮箱表（邮箱 id、`relayAuth` 的 SHA-256、当前两条连接）。**不写磁盘、不排队、不补发**：对端不在线时那一帧直接丢掉，重连后以电脑为准。
- 所以中继重启 = 所有连接断开、所有邮箱清空，手机与电脑重连后重建。
- 日志里只有邮箱前缀（前 6 个字符）、角色与关闭原因；**relay 凭据、访问口令、帧内容都不进日志**（访问口令本身也不会被打印，启动行只说「有 / 没有」）。

## 构建

```bash
cd apps/desktop-go
go build -o mobilecp-relay ./cmd/mobilecp-relay
```

产物是单个静态可执行文件（除 CGO 依赖外无运行时依赖），拷到中继服务器上就能跑。

## 参数

| 参数                     | 默认值             | 说明                                                                         |
| ------------------------ | ------------------ | ---------------------------------------------------------------------------- |
| `-listen`                | `127.0.0.1:47910`  | 监听地址。默认只在本机回环上；对外请放在带 TLS 的反向代理后面（见下）。      |
| `-access-secret-file`    | 空（不启用）       | 可选访问口令文件。读入后去掉首尾空白；必须非空，且只能用 `[A-Za-z0-9._~-]`。 |
| `-max-frame`             | `1048576`（1 MiB） | 单条消息的字节上限。超了断开连接（WebSocket 1009）。                         |
| `-idle`                  | `10m`              | 空闲探活间隔：静默这么久才按需探活，静默超过 **3 倍**才断开。范围 1s–24h。   |
| `-max-mailboxes`         | `10000`            | 内存里同时存在的邮箱上限。满了新邮箱一律 503。                               |
| `-tls-cert` / `-tls-key` | 空（不启用）       | 可选：自己终止 TLS。**要么都给，要么都不给**；给了就不用再挂反向代理。       |

端点：

- `GET /healthz` → `200 ok`，给反向代理 / systemd / 监控健康检查用；
- `GET /v1/mailbox/{mailboxId}` → WebSocket 升级。认证放在 `Sec-WebSocket-Protocol` 子协议里
  （`nomi-relay.v1`、`nomi-relay-role.desktop|phone`、`nomi-relay-auth.<relayAuth>`，设了口令时再加
  `nomi-relay-access.<口令>`）。缺了或不对在升级之前就回 401，不带具体原因。

启动时往 stderr 打一行，包含监听地址、TLS 开 / 关、访问口令有 / 无：

```text
level=INFO msg="mobilecp-relay starting" listen=127.0.0.1:47910 url=http://127.0.0.1:47910 tls=off access_secret=off max_frame=1048576 idle=10m0s max_mailboxes=10000
```

收到 `SIGINT` / `SIGTERM` 时：先 `Shutdown`（最多 10 秒），再用关闭码 4003（`relay shutting down`）关掉所有中继连接，然后退出。

## 放在反向代理后面（推荐）

中继本身默认只听回环、讲明文 HTTP；对外时由 Caddy 或 nginx 终止 TLS。需要：**WebSocket 升级**透传、
`/v1/mailbox/` 与 `/healthz` 两条路径转发、请求头 / 空闲超时别短于中继的空闲周期（心跳间隔 ≤ `-idle`）。

### Caddy

```caddyfile
relay.example.com {
    reverse_proxy 127.0.0.1:47910
}
```

Caddy 默认就透传 `Upgrade` / `Connection` 头，自动申请证书，不用额外配置。

### nginx

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    http2 on;
    server_name relay.example.com;

    ssl_certificate     /etc/letsencrypt/live/relay.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/relay.example.com/privkey.pem;

    # 必须有：curl / 监控看健康检查
    location = /healthz {
        proxy_pass http://127.0.0.1:47910;
    }

    # WebSocket 升级：认证在子协议里，必须透传 Sec-WebSocket-Protocol（默认就透传，别删）。
    location /v1/mailbox/ {
        proxy_pass http://127.0.0.1:47910;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_read_timeout 3600s;   # 长连接：要大于中继的空闲周期
        proxy_send_timeout 3600s;
        proxy_buffering off;
    }
}
```

> 反向代理会额外看到一个东西：客户端 IP 会它转给你（`X-Real-IP` / `X-Forwarded-For`）。中继自己不做速率限制之外的访问控制，要限制来源就在代理层做（例如只允许已知出口、加 `allow` / `deny`）。

## systemd

```ini
# /etc/systemd/system/mobilecp-relay.service
[Unit]
Description=Nomi mobile control plane relay (optional, self-hosted)
After=network-online.target
Wants=network-online.target

[Service]
DynamicUser=yes
# 只用高端口，不需要任何额外能力 / 特权。
AmbientCapabilities=
CapabilityBoundingSet=
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallFilter=@system-service
SystemCallArchitectures=native
ReadOnlyPaths=/etc/mobilecp-relay

# 访问口令（可选）：文件属主给 root、权限 0640，组给动态用户。见下文。
# LoadCredential=access-secret:/etc/mobilecp-relay/access-secret

ExecStart=/usr/local/bin/mobilecp-relay -listen 127.0.0.1:47910 \
    -tls-cert /etc/mobilecp-relay/tls.crt -tls-key /etc/mobilecp-relay/tls.key
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=2s
TimeoutStopSec=20s

[Install]
WantedBy=multi-user.target
```

- `DynamicUser=yes`：运行时给一个临时的、无家目录的系统用户，进程不需要 root、不需要任何 capability（监听的是 127.0.0.1:47910 这种高端口）。口令文件与证书只需要「读」，用 `ReadOnlyPaths` 即可。
- 不用 `-tls-*`、把 TLS 交给 Caddy / nginx 时，把那两行去掉即可（`ExecStart` 里只留 `-listen`）。
- 停止由 systemd 发 `SIGTERM`（`TimeoutStopSec` 要大于中继的 10 秒收尾时间），进程会优雅退出。

## 访问口令（可选）

给中继设一个口令，相当于「要连我的中继，先知道这个口令」——它挡的是「知道一个邮箱 id 就能来试」的闲人，
**不替代**两端的加密（加密始终在，口令只是入口的一层）。用法：

```bash
# 生成一个 32 字节随机口令（只用 URL 安全字符）
head -c 32 /dev/urandom | base64url  # 或：openssl rand -base64 32 | tr '+/' '-_' | tr -d '='
printf '%s\n' '<口令>' > /etc/mobilecp-relay/access-secret
chmod 600 /etc/mobilecp-relay/access-secret
```

```bash
mobilecp-relay -listen 127.0.0.1:47910 -access-secret-file /etc/mobilecp-relay/access-secret
```

规则与理由：

- 口令**作为 WebSocket 子协议**发送（`nomi-relay-access.<口令>`），所以只能是 URL 安全的令牌字符 `[A-Za-z0-9._~-]`；
  含空白、逗号、冒号、非 ASCII 的口令会让程序在启动时报错退出（错误里只有文件名，不打印口令）。
- 长度 1–110 字节（子协议名整体控制在 WebSocket 惯例的 128 字节内）。
- 文件要**非空**；首尾空白会被去掉（`printf` 结尾的换行没问题）。
- 口令本身不写日志；启动行只说 `access_secret=on`。它会在两端的连接设置里出现一次（手机流经电脑、电脑流经它），
  和其他子协议一样不是密文，所以**用 TLS**（上面反向代理 / `-tls-*` 都是这个意思）。
- 反过来说：**不设口令也能用**，安全性靠 `relayAuth` + 端到端加密，口令只是额外的门槛。

## 限制

- **速率**：每条连接每个方向 200 帧/秒、突发 400；超了以关闭码 4001 断开。
- **帧大小**：单条消息上限 `-max-frame`（默认 1 MiB），超了以 1009 断开。
- **邮箱数**：内存里最多 `-max-mailboxes` 个邮箱同时存在，满了新邮箱 503（已有的不受影响）。
- **空闲**：`-idle` 这么久没有动静才探活，静默超过 `3 × -idle` 以 4002 断开。
- **同角色顶替**：一个邮箱只有一个桌面位、一个手机位；同角色新连接顶掉旧的（旧连接 4000）。
- **慢对端**：对端读得太慢时它的待发队列会满，中继断开它，不无限缓冲。
- 中继**不提供**在线状态、消息补发、多设备（一个邮箱只连一台手机）；它也不做版本协商之外的任何应用层逻辑。

## 怎么接到桌面和手机

桌面已经有入口：设置 → 实验性功能 → 手机连接 →「自托管中继」（也可在「隐私与权限 → 手机」里看到）。默认关闭。打开后填你自己的 `wss://` 地址和可选访问口令，电脑会为每台在配对时拿到中继密钥的手机连一条出站连接。

手机没有手填中继地址的设置。配对（局域网或你自己的通道，不能经中继）时会拿到 `relayKey` 和邮箱名，存在系统钥匙串里；之后在已鉴权的直连上通过 `relay.info` 记下中继地址和访问口令。离开局域网后，连接顺序是：保存地址 → 同指纹的 mDNS → 已记下的自建通道地址 → 用户自己的中继。

本程序仍然要你自己构建、部署（见上文）。没有打进桌面发布包的 CI。

## In English

`mobilecp-relay` is an **optional, self-hosted** relay for Nomi's phone control plane. When the phone
cannot reach the computer on the LAN, both sides connect to this relay and it forwards their already
end-to-end-encrypted WebSocket binary frames verbatim. It is **off by default, never required, and
Nomi operates no public relay**.

- **Sees**: mailbox id, relay credential (`relayAuth`, derived one-way from `relayKey`), frame sizes,
  direction, timing, and the IPs of both ends (plus its own access secret, if set).
- **Cannot see**: the relay key, device tokens, or any `mobilecp.v1` plaintext. It cannot read or forge frames.
- **Stores nothing**: in-memory mailboxes only, no queueing, no replay; the computer remains the source
  of truth and must stay online. The relay exposes `/healthz` and `/v1/mailbox/{id}` (WebSocket,
  auth via subprotocols). Put it behind Caddy or nginx with TLS, or pass `-tls-cert` / `-tls-key`.
  Logs never contain the access secret, the relay credential, or frame contents.

```bash
cd apps/desktop-go && go build -o mobilecp-relay ./cmd/mobilecp-relay
./mobilecp-relay -listen 127.0.0.1:47910 [-access-secret-file <file>] [-max-frame 1048576] \
    [-idle 10m] [-max-mailboxes 10000] [-tls-cert <crt> -tls-key <key>]
```

The desktop already has a settings entry for a self-hosted relay (off by default). The phone records
the relay key at pairing time and the relay URL from `relay.info` on an authenticated direct link;
it does not have a manual relay-address form. Pairing cannot go through the relay.

## 延伸

- 设计与威胁模型：[手机控制面 · 可选中继](../../../../docs/design/mobile-control-plane.md#可选中继三期端到端加密)
- 用户向说明：[远程与隧道](../../../../docs/features/mobile-control-reachability.md)
