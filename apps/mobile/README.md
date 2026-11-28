# Nomi 手机外壳（iOS / Android）

桌面端手机控制面的原生外壳：把控制服务自带的 PWA（`apps/desktop-go/internal/core/mobilecp/pwa`）原样打包进来，
外壳只补浏览器做不到的三件事。它是电脑旁边的第二块屏 / 遥控器，**不是**第二个编辑器或终端，也不是云端聊天 App：
会话、工具、文件与 CLI 登录状态都留在电脑上，电脑要开着并在线。

| 外壳补的事       | 怎么做                                                                                                                                                                                             | 代码                                                               |
| ---------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| 凭据进系统钥匙串 | 连接信息那一条（设备 token、中继密钥、地址、证书固定值，键 `nomi.mobilecp.v1`）只写 iOS Keychain（`AfterFirstUnlockThisDeviceOnly`）/ Android Keystore 加密的存储，不进 localStorage；不随备份迁走 | `ios/NomiPhone/Keychain.swift`、`android/…/SecureStore.kt`         |
| 证书固定         | 直连电脑时只认 SHA-256(SPKI) 等于配对载荷 `tls.spkiSha256` 的那把公钥，自签证书不用装进系统；对不上就不开 WebSocket。经中继时按系统根证书校验                                                      | `ios/NomiPhone/PinnedWebSocket.swift`、`android/…/PinnedSocket.kt` |
| 配对链接         | 系统把 `nomi-phone://pair#…` 交给外壳，外壳转给页面完成配对                                                                                                                                        | `AppDelegate.swift`、`AndroidManifest.xml`                         |

外壳里**没有**供应商 API Key、CLI 令牌：它们本来就不经过这条协议，也不会被发到手机上。界面缓存（会话列表 / 记录）
仍在 WebView 自己的 localStorage 里（应用沙盒内，丢了能从电脑重新拿）；电脑上的记录才是权威。

## 结构

```
apps/mobile/
  shared/native-bridge.js       页面与外壳之间的桥（两个平台共用；有单测）
  scripts/bundle-web.mjs        把 PWA + 桥打包成外壳的 web/ 目录（去掉 sw.js / manifest，CSP 改成 connect-src 'none'）
  ios/project.yml               XcodeGen 规格 → NomiPhone.xcodeproj（不入库）
  ios/NomiPhone/*.swift         WKWebView + 自定义 scheme（nomi-app://localhost）+ 钥匙串 + 固定证书的 WebSocket
  android/                      Gradle（Kotlin DSL）工程：WebView + WebViewAssetLoader + Keystore + OkHttp
```

桥的消息（只接受主框架、外壳自己来源的页面）：`secure.set` / `secure.remove`、`ws.open {url, protocols, pin}` /
`ws.send` / `ws.close`；外壳回调 `window.nomiNative._socket(id, type, payload)` 与 `_pairLink(href)`。
`pin` 为字符串时是直连电脑（必须 `wss` + 64 位小写 hex），为 `null` 时是经中继。Android 用
`addWebMessageListener` / `addDocumentStartJavaScript`（按来源限制），不用 `addJavascriptInterface`。

## 构建

需要：Node 20+（打包 PWA），以及

- **iOS**：macOS + Xcode 15+、[XcodeGen](https://github.com/yonaskolb/XcodeGen)。
  ```sh
  cd apps/mobile/ios && xcodegen generate && open NomiPhone.xcodeproj
  ```
  在 Signing & Capabilities 里选你自己的 Team，真机运行。构建前的 “Bundle PWA” 阶段会调 `bundle-web.mjs`。
- **Android**：JDK 17、Android SDK（compileSdk 35）、Gradle 8.9+。仓库里没放 Gradle wrapper 的二进制 jar：
  ```sh
  cd apps/mobile/android && gradle wrapper --gradle-version 8.10.2 && ./gradlew :app:assembleDebug
  ```
  release 包用你自己的 keystore 签名（`signingConfigs` 不入库）。

单测（不需要 Xcode / Android SDK）：

```sh
node --test apps/mobile/shared/native-bridge.test.mjs apps/mobile/scripts/bundle-web.test.mjs
# 桥 + 真实 PWA 客户端 + 真实控制服务 / 中继的端到端（外壳一侧在 Node 里模拟）：
cd apps/desktop-go && go test ./internal/core/mobilecp -run TestNativeShellBridgeEndToEnd
```

## 签名与发布

签名证书、描述文件、keystore、App Store / Play 账号都是你自己的，仓库里不放任何签名信息；本仓库也不发布商店包。

## 还没验收的部分

这个仓库的开发环境里没有 Xcode / Swift、JDK / Android SDK / Gradle，也没有真机：Swift 与 Kotlin 代码**没有编译过、
没有在设备上跑过**。已经自动验证的是桥本身、打包脚本，以及「桥 + PWA 客户端 + 真实控制服务与中继」在 Node 里
模拟外壳的端到端。完整清单与验收步骤见 [`docs/features/mobile-control-acceptance-gaps.md`](../../docs/features/mobile-control-acceptance-gaps.md)。
