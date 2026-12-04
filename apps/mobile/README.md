# Nomi 手机 App（Flutter）

手机是电脑的第二块屏幕和遥控器：会话、工具、文件、CLI 登录状态都留在电脑上，电脑要开着、在线。
协议见 `docs/design/mobile-control-plane.md`（mobilecp.v1），界面原则见同一文档的「Flutter 手机 App」一节。

## 结构

- `lib/core/`：纯 Dart 客户端（不依赖 Flutter，可以 `dart run`）：配对链接、证书 SPKI 固定直连、
  mDNS 找回、可选中继（HKDF + AES-256-GCM）、回退与退避重连、会话流合并。
- `lib/platform/`：接系统的部分：
  - `secure_store.dart`：设备 token、中继钥匙只进系统钥匙串。iOS Keychain「首次解锁后、仅本机」、
    不同步 iCloud；Android Keystore 包裹的 AES-GCM，不随备份迁移。iOS 删 App 后钥匙串还在，
    所以首次安装（App 数据里没有标记文件）会先清掉残留凭据，手机重新配对。
  - `file_cache.dart`：会话列表与对话记录的缓存，放在系统缓存目录（两端都不进备份，系统可清理），
    原子写入，只保留最近 30 个会话的记录；本地回显（还没到电脑的消息）不落盘。没有任何凭据。
  - `multicast.dart`：Android 上 mDNS 查找期间持有 WifiManager.MulticastLock（见 MainActivity.kt）。
  - `bootstrap.dart`：把上面这些接到 `NomiClient`。
- `lib/ui/`：界面（按 `docs/design/mobile-control-plane.md` 的 9 条界面原则与视觉规范）：
  - `app.dart`：一条导航栈；没凭据时是配对页，有就是会话列表；`nomi-phone://pair` 深链接（app_links，
    冷启动的那条也收得到）；回到前台立刻重连。已配对时再打开配对链接会先问要不要换电脑。
  - `pair_screen.dart` / `scan_screen.dart`：扫码（mobile_scanner）、粘贴链接、深链接，以及输入短码（同一局域网，经 mDNS 找到电脑；电脑确认这台手机后才下发凭据）。错误用人话说。
  - `sessions_screen.dart`：底栏第一栏「会话」。顶栏是设备胶囊（打开选择设备抽屉）、「会话」与「新建会话」入口（接通 `sessions.runtimes` / `sessions.create`）；内置四态分段筛选「全部 / 运行中 / 待确认 / 已完成」，全部视图下「置顶重点」列出进行中 / 待确认会话，保留真实 Agent 图标；状态行常驻标题下方（直连 · 局域网 / 你的通道 / 本机，经中继 · 端到端加密，离线 · 倒计时与「重试」）。
  - `session_screen.dart`：倒序虚拟列表，用户消息靠右浅底气泡、助手全宽、工具调用一行可展开、系统消息居中小字；往上翻时
    流式消息不推动视图（`_AnchorPhysics` 同帧补偿）；流式输出时只有那一行重绘
    （按消息的修订号）；离开底部出现「回到最新」；审批卡固定在输入框上方（拒绝描边、批准实心，计划只能拒绝，
    「还有 n 张」）；输入框带发送与停止。离线时输入框和审批卡都不可用并说明原因，只看缓存。
  - `settings_screen.dart`：电脑名、连接、证书指纹、已配对设备（标出本机）、语言（跟随系统 / 中文 / English）、
    撤销这台手机（调 `devices.revoke` 并清本地）、忘记这台电脑（只清本地）。
  - `markdown.dart` + `md/`：会话 Markdown，对齐桌面 Agents 会话（`packages/ai-chat` 的 `Markdown.tsx`）。
    - 解析用 `markdown` 包，渲染自己写。支持 GFM 表格（横向滚动）、任务列表、删除线、http(s) / www 字面链接（去掉末尾中文标点），以及引用、分割线和嵌套列表；
      标题降一级。
    - 安全：不渲染原始 HTML，只有不带属性的 `<br>` 变换行。链接只放行 http / https / mailto；
      图片只放行 https / `data:image/` / `blob:` / `chat-asset://`，失败、不支持或是本机路径时都显示占位。
    - 代码块：语言名、复制和高亮。高亮用 `re_highlight`，语言集与桌面 lowlight common 相同（37 种），配色直接用主题 token（同桌面 `.hljs-*`）；
      语言未知、没写语言或写 `no-highlight` 时不高亮。Mermaid 只按源码显示。
    - 流式：按桌面 `splitMarkdownChunks` 分块，已结束的块复用同一个 widget，节流 66–320ms；
      最后一块还在未闭合的围栏里时不高亮。
    - 用户气泡用 `LinkifiedText`（同桌面 `UserMessageLinks`）：原文不变，只有链接可点。
      计划审批卡和子代理（Task / Agent）的工具结果也走同一个渲染器。
      `widgets.dart`：品牌标、状态行、骨架、空状态、提示条、分组卡片、主按钮、会话头像。
  - `strings.dart`：中英文全部文案；`theme.dart`：全部设计 token（`NomiColors` / `NomiType` 两个 ThemeExtension 与
    间距、圆角、动效、尺寸常量），浅色 / 深色，中文按平台回退字体；`prefs.dart`：只存语言，
    放在 App 数据目录，不进钥匙串。
- 配色（2026-11-29 用户要求）：`theme.dart` 的 `NomiColors.light` / `.dark` 就是桌面默认的 `light` / `dark`（`packages/ui/src/tokens.css`），
  纯色底，主按钮是桌面 primary（浅 `#9d3f29` 白字 / 深 `#f08a5d` 深色字），阴影是中性黑；不再用暖色稿。
- 第五版（三栏架构与视觉 / Markdown / 启动动效升级）：底栏精简为三栏「会话 / 工作台 / 设置」，移除冗余的 `Agents` 独立栏与假占位指标，统一改用基于 Tabler Icons（MIT）的 1.75px 线性图标 `icons.dart` 与收敛的字重/切面边框令牌。`home_screen.dart`（三栏外壳与跨端工作台：待审批速达、主机状态与会话跳转指标、文件传输、任务同步、设备与推送入口）、`sessions_screen.dart`（会话列表与四态筛选）、`settings_screen.dart`（一行三列外观切换、连接的电脑、任务提醒、后台推送、诺米形象）、`devices_screen.dart`（选择设备抽屉、我的设备、设备详情）、`features_screen.dart`（`files.*` 双向文件传输与 `WorkspaceSync` 离线快照同步）。
- 第六版（桌面端齐平与手机灵动岛 / Live Updates 适配）：
  - **工作区改动审查**：接通 `sessions.changes`（`diff_sheet.dart`）实时获取当前 Git 分支与文件 Diff，在会话顶栏展示改动计数徽标并支持展开逐行红绿对比；
  - **细粒度审批**：支持手机端直接批准执行计划（逐步确认 / 自动允许改文件）、`allow_session` 会话级允许，以及附带修改意见拒绝（`Feedback`）；
  - **多模态图片与历史分页**：支持在输入框选图分片上传（`sessions.image.start/chunk/finish`）发送，对话与 Markdown 渲染通过 `sessions.image.get` 拉取 `chat-asset://` 图片并支持全屏缩放预览；长对话支持上滑到底端（记录最早端）向上分页加载更早消息；
  - **结构化 Trace 与快捷输入**：直出后端结构化 `thinking` / `tool` / `agent` / `plan` 轨迹及耗时统计；会话列表支持关键词搜索与项目胶囊筛选；输入栏支持 `/` 快捷斜杠指令面板、`nomi/speech` 原生语音听写与克制触觉反馈；`ArtImage` 统一改用 `assets/brand/nomi-halfbody.webp` 透明立绘 + 柔和径向光晕；
  - **灵动岛与系统实时状态**：`lib/platform/live_activity.dart` + `lib/ui/live_island.dart` + iOS Widget Extension（`ios/NomiLiveActivity/`，ActivityKit 灵动岛与锁屏实时活动）+ Android API 36 Live Updates（`MainActivity.kt` 的 `ProgressStyle` 胶囊通知及快捷批准/拒绝广播），支持顶部灵动岛切换会话与一键批准（设置页 `prefs.liveIsland` 控制）。
- `lib/ui/md/math.dart` + `markdown.dart`：新增 GFM Alerts（`[!NOTE]` 等）、`diff` 围栏逐行高亮、超长代码块折叠与自动换行、原位复制反馈、桌面级纯横线表格、轻量 LaTeX 数学公式与会话内 `💭` / `🔧` 轨迹折叠块，并修复了单段定稿消息未命中 AST 缓存的问题。
- `assets/placeholder/`：**占位素材**，从设计稿裁出（欢迎页插画、三个小人物、头像），自带桃色底，不是透明图；
  正式发布前必须换成正式稿。人物插画默认只在欢迎页显示，其余页面由「通用设置 → 显示诺米形象」开关控制（默认关闭，存在 `prefs.json`）。Logo 已换成正式品牌标，不再用占位图。
- `lib/ui/brand_svgs.dart`：**生成文件**（`scripts/brand/build-mobile-icons.py`），内含 Nomi 标 / 字标（`docs/brand`，MIT）
  与 Agent 图标 SVG。Agent 图标取自 `packages/ui/src/brand/icons.ts`（@lobehub/icons-static-svg，MIT，
  Copyright (c) 2023 LobeHub），和桌面端同一套，映射同 `endpointGlyphs.ts`：claude → claudecode、codex → codex-color、
  gemini → gemini（彩色）、grok → grok（单色，跟随文字色）、nomi / 空 → 官方 N 标（奶油底 `#FCEFE1`）、
  未知 → 通用图标（不编造第三方商标）。
- `lib/main.dart`：组装客户端、偏好与深链接流，启动 App。
- `tool/e2e_client.dart`：给桌面 Go 测试 `TestDartClientEndToEnd` 用的集成脚本。

## 平台配置

- Android：`INTERNET`、`ACCESS_WIFI_STATE`、`CHANGE_WIFI_MULTICAST_STATE`、`CAMERA`（扫配对二维码）；
  `allowBackup=false`、`fullBackupContent=false`、`data_extraction_rules.xml`（云备份与换机迁移都排除）；
  `nomi-phone://pair` 深链接由 app_links 处理（关掉 Flutter 自带的深链接路由）。
- iOS（Info.plist）：相机、本地网络用途说明，`NSBonjourServices = _nomimobilecp._tcp`，
  `nomi-phone` URL scheme。没有放宽 ATS：Dart 的 socket 不经过 ATS，连接安全靠证书固定。
- 包名：Android `agents.nomi.nomi_mobile`（applicationId 与 namespace）；iOS Bundle ID `agents.nomi.nomi-mobile`
  （Apple 的 Bundle ID 不允许下划线）；Dart 包名 `nomi_mobile`（Dart 包名不能带点）；钥匙串 service /
  Android 存储命名空间 `agents.nomi.nomi_mobile`。

## 应用图标与启动画面

全部由 `python3 scripts/brand/build-mobile-icons.py [预览目录]` 从仓库品牌资源生成（需要 Pillow + headless Chrome），
默认变体 B · ink，与桌面一致（`docs/brand/icon-variants/README.md`、`docs/BRAND.md` §4）：

- iOS `AppIcon.appiconset`：满版不透明方图（ink 渐变铺满、无圆角、无 alpha，系统自己切圆角），N + 星按 ink-flat 的位置；
  ≤58px 用 flat-small 的加粗图形。
- Android：adaptive icon（`mipmap-anydpi-v26/ic_launcher(_round).xml`，背景 = ink 渐变，前景 = N + 星，整个图形落在
  66dp 安全圆内，圆形 / 方圆 / 水滴遮罩都不会切到）；各密度的传统 `ic_launcher` / `ic_launcher_round`（48 / 72px 用
  flat-small）。
- 启动画面：Android `launch_background`（官方奶油 / 墨色底板 `#FCEFE1` / `#33291F` + 居中 N 标，`drawable-night-*` 是奶油色 N），
  Android 12+ 系统闪屏底色与图标（`values-v31`，图标也用 N 标，避免跳到启动器图标再跳到 Flutter）；
  iOS `LaunchImage`（浅 / 深两套）+ `LaunchBackground` 颜色。与 Flutter 冷启动动画的首帧对齐。
- Flutter 冷启动动画（`lib/ui/splash.dart`）：约 0.86 秒纯矢量品牌徽标动效，承接原生首帧（奶油 / 墨色底板 + 居中 88pt 波浪 N 标与星光）后，叠加暖橙光晕与四芒星弹性绽放，下方展开官方英文字标 **Nomi** 锁紧，并平滑过渡融入应用主页底色；关闭动画时直接展示静态锁紧构图并短暂停留。右上角有「跳过」胶囊按钮；配对 / 提醒深链接也会立刻结束动画。
- 不改 N 的颜色、不旋转、不拉伸、不加描边阴影、不拆星光。

## 构建与测试（Linux 盒子上）

```sh
. /workspace/toolchains/env.sh          # Flutter 3.50 + JDK 17 + Android SDK 36 / NDK 28
flutter pub get
flutter analyze
flutter test                            # 协议、共用加密向量、客户端状态机、存储、界面 widget 测试
flutter build apk --debug               # build/app/outputs/flutter-apk/app-debug.apk（开发用，三套 ABI + JIT，约 210MB）
# 试装包：只要 arm64，约 26MB；x86_64 / armeabi-v7a 的第三方 .so（ML Kit 扫码）由 build.gradle.kts 按
# target-platform 排除。release 目前用 debug 签名（盒子上的 ~/.android/debug.keystore），没有正式密钥，不能上架。
# --split-debug-info 把 Dart 符号拆到仓库外（崩溃栈用 `flutter symbolize` 还原），
# 包小约 1.2MB，正好抵掉代码高亮的语法表。
flutter build apk --release --target-platform android-arm64 \
  --split-debug-info=/workspace/nomi-mobile-artifacts/symbols-release-arm64
# 主要界面截图（真字体渲染，输出 v3- / v3b- / v3c- / v3d- / v3e- / v2s1- / v2s2-*.png；字体目录里要有 NotoSansSC-Regular.otf / -Bold.otf、RobotoMono.ttf）：
NOMI_SHOT_FONTS=/workspace/toolchains/shot-fonts NOMI_SHOTS=/workspace/nomi-mobile-artifacts \
  flutter test test/screenshots_test.dart --name v2s1 --update-goldens
# 历史 v3 套图仍可输出到 screenshots/ 子目录。
# 真实控制服务 + 中继跑 Dart 客户端（在 apps/desktop-go 下）：
go test -race ./internal/core/app/mobilecp -run TestDartClientEndToEnd
```

截图测试不是 golden 对比（各平台字体渲染不同），平时 `flutter test` 会跳过它。

widget 测试用内存里的假电脑（`test/fake_server.dart`、`test/ui_harness.dart`）。Flutter 的假时钟不会跑根 zone 的
microtask，所以核心代码里取消订阅不去 `await`（`Rpc.close`、`NomiClient._drop`），否则测试会卡住；
取消本身是立即生效的。

iOS 只能在 macOS + Xcode 上构建与签名，Linux 上没有验证。
