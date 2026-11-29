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
- `lib/main.dart`：目前只是启动页（界面等原则确认后再做）。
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

## 构建与测试（Linux 盒子上）

```sh
. /workspace/toolchains/env.sh          # Flutter 3.50 + JDK 17 + Android SDK 36 / NDK 28
flutter pub get
flutter analyze
flutter test                            # 协议、共用加密向量、客户端状态机、存储、启动页
flutter build apk --debug               # build/app/outputs/flutter-apk/app-debug.apk
# 真实控制服务 + 中继跑 Dart 客户端（在 apps/desktop-go 下）：
go test -race ./internal/core/mobilecp -run TestDartClientEndToEnd
```

iOS 只能在 macOS + Xcode 上构建与签名，Linux 上没有验证。
