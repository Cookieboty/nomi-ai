import UIKit
import UniformTypeIdentifiers
import WebKit

// 外壳的唯一界面：一个 WKWebView，打开打包在 App 里的 PWA（nomi-app://localhost/index.html）。
// 页面与外壳之间只有 native-bridge.js 定义的那几条消息：
//   secure.set / secure.remove（钥匙串）、ws.open / ws.send / ws.close（原生拨号）；
// 外壳回调 window.nomiNative._socket(...) 与 _pairLink(...)。只接受主框架、外壳自己来源的消息。
final class ShellViewController: UIViewController, WKScriptMessageHandler, WKNavigationDelegate {
    static let scheme = "nomi-app"
    static let host = "localhost"

    private var webView: WKWebView!
    private var sockets: [Int: PinnedWebSocket] = [:]
    private var pendingPairLinks: [String] = []
    private var loaded = false

    override func viewDidLoad() {
        super.viewDidLoad()
        let config = WKWebViewConfiguration()
        config.setURLSchemeHandler(BundleSchemeHandler(), forURLScheme: Self.scheme)
        config.userContentController.add(WeakHandler(self), name: "nomi")
        config.websiteDataStore = .default() // 界面缓存（不是凭据）留在 WebView 的 localStorage
        webView = WKWebView(frame: view.bounds, configuration: config)
        webView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        webView.navigationDelegate = self
        webView.allowsLinkPreview = false
        view.addSubview(webView)
        loadShell()
    }

    // 每次加载前重新注入钥匙串里的那一条（读完桥就把全局变量删掉，见 native-bridge.js）
    private func loadShell() {
        let ucc = webView.configuration.userContentController
        ucc.removeAllUserScripts()
        let initJSON = Self.json(["platform": "ios", "secure": Keychain.snapshot()])
        ucc.addUserScript(WKUserScript(
            source: "window.__nomiNativeInit = \(initJSON);",
            injectionTime: .atDocumentStart,
            forMainFrameOnly: true
        ))
        loaded = false
        webView.load(URLRequest(url: URL(string: "\(Self.scheme)://\(Self.host)/index.html")!))
    }

    func handlePairLink(_ url: URL) {
        guard url.scheme?.lowercased() == "nomi-phone" else { return }
        if loaded { deliverPairLink(url.absoluteString) } else { pendingPairLinks.append(url.absoluteString) }
    }

    private func deliverPairLink(_ href: String) {
        call("window.nomiNative && window.nomiNative._pairLink(\(Self.json(href)))")
    }

    // MARK: WKNavigationDelegate

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        loaded = true
        let links = pendingPairLinks
        pendingPairLinks.removeAll()
        links.forEach(deliverPairLink)
    }

    // 页面只能待在外壳自己的来源里；别的导航一律拒绝（不在 WebView 里打开任意网页）
    func webView(
        _ webView: WKWebView,
        decidePolicyFor action: WKNavigationAction,
        decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
        let u = action.request.url
        decisionHandler(u?.scheme == Self.scheme && u?.host == Self.host ? .allow : .cancel)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        closeAllSockets()
        loadShell()
    }

    // MARK: WKScriptMessageHandler

    func userContentController(_ ucc: WKUserContentController, didReceive message: WKScriptMessage) {
        guard message.frameInfo.isMainFrame,
              message.frameInfo.securityOrigin.protocol == Self.scheme,
              let m = message.body as? [String: Any],
              let op = m["op"] as? String
        else { return }
        switch op {
        case "secure.set":
            if let k = m["key"] as? String, let v = m["value"] as? String { Keychain.set(k, v) }
        case "secure.remove":
            if let k = m["key"] as? String { Keychain.remove(k) }
        case "ws.open":
            open(m)
        case "ws.send":
            guard let id = Self.int(m["id"]), let s = sockets[id] else { return }
            if let t = m["text"] as? String { s.send(text: t, data: nil) }
            else if let b = m["b64"] as? String, let d = Data(base64Encoded: b) { s.send(text: nil, data: d) }
        case "ws.close":
            guard let id = Self.int(m["id"]), let s = sockets[id] else { return }
            s.close(code: Self.int(m["code"]) ?? 1000, reason: m["reason"] as? String ?? "")
        default:
            return
        }
    }

    private func open(_ m: [String: Any]) {
        guard let id = Self.int(m["id"]),
              let s = m["url"] as? String, let url = URL(string: s)
        else { return }
        let protocols = (m["protocols"] as? [String]) ?? []
        let pin = m["pin"] as? String // NSNull → nil：经中继
        let emit: PinnedWebSocket.Emit = { [weak self] type, payload in
            guard let self else { return }
            if type == "close" { self.sockets[id] = nil }
            self.call("window.nomiNative._socket(\(id), \(Self.json(type)), \(Self.json(payload)))")
        }
        guard let sock = PinnedWebSocket(url: url, protocols: protocols, pin: pin, emit: emit) else {
            emit("error", [:])
            emit("close", ["code": 1015, "reason": "refused", "wasClean": false])
            return
        }
        sockets[id] = sock
    }

    private func closeAllSockets() {
        for s in sockets.values { s.close(code: 1001, reason: "") }
        sockets.removeAll()
    }

    private func call(_ js: String) {
        webView.evaluateJavaScript(js, completionHandler: nil)
    }

    private static func int(_ v: Any?) -> Int? {
        (v as? NSNumber)?.intValue
    }

    static func json(_ v: Any) -> String {
        guard JSONSerialization.isValidJSONObject([v]),
              let d = try? JSONSerialization.data(withJSONObject: [v], options: [.fragmentsAllowed]),
              let s = String(data: d, encoding: .utf8)
        else { return "null" }
        return String(s.dropFirst().dropLast()) // 包一层数组再去掉，字符串 / 字典都能安全编码
    }
}

// WKUserContentController 会强引用 handler：中间隔一层弱引用，免得控制器释放不掉
private final class WeakHandler: NSObject, WKScriptMessageHandler {
    weak var target: WKScriptMessageHandler?
    init(_ target: WKScriptMessageHandler) { self.target = target }
    func userContentController(_ ucc: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(ucc, didReceive: message)
    }
}

// 从 App 包里的 web/ 目录读页面（bundle-web.mjs 打包进来的那一份）。自定义 scheme 的页面是安全上下文，
// WebCrypto（中继的端到端加密要用）与 ES 模块都可用；只读 web/ 目录里的文件，不能 ../ 出去。
final class BundleSchemeHandler: NSObject, WKURLSchemeHandler {
    private let root = Bundle.main.resourceURL!.appendingPathComponent("web", isDirectory: true).standardizedFileURL

    func webView(_ webView: WKWebView, start task: WKURLSchemeTask) {
        guard let url = task.request.url, url.host == ShellViewController.host else {
            task.didFailWithError(URLError(.badURL))
            return
        }
        let path = url.path.isEmpty || url.path == "/" ? "/index.html" : url.path
        let file = root.appendingPathComponent(String(path.dropFirst())).standardizedFileURL
        guard file.path.hasPrefix(root.path + "/"), let data = try? Data(contentsOf: file) else {
            task.didReceive(HTTPURLResponse(url: url, statusCode: 404, httpVersion: "HTTP/1.1", headerFields: [:])!)
            task.didFinish()
            return
        }
        let mime = UTType(filenameExtension: file.pathExtension)?.preferredMIMEType ?? "application/octet-stream"
        let type = file.pathExtension == "js" ? "text/javascript" : mime
        let headers = [
            "Content-Type": type + (type.hasPrefix("text/") ? "; charset=utf-8" : ""),
            "Cache-Control": "no-store",
        ]
        task.didReceive(HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: headers)!)
        task.didReceive(data)
        task.didFinish()
    }

    func webView(_ webView: WKWebView, stop task: WKURLSchemeTask) {}
}
