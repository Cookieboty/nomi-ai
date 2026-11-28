import Foundation

// 外壳原生拨的一条 WebSocket（URLSessionWebSocketTask），事件交回桥（native-bridge.js 的 _socket）。
//   - pin 不为 nil：直连电脑。只认叶子证书公钥的 SHA-256(SPKI) 等于 pin 的那台（自签证书不用装进系统；
//     固定值替代了主机名校验，因为电脑的地址常常是局域网 IP）。对不上就取消握手，WebSocket 根本不会打开。
//   - pin 为 nil：经中继。按系统根证书与主机名正常校验；只允许 wss（回环地址上的 ws 留给本机调试）。
final class PinnedWebSocket: NSObject, URLSessionWebSocketDelegate {
    typealias Emit = (_ type: String, _ payload: [String: Any]) -> Void

    private let pin: String?
    private let emit: Emit
    private var session: URLSession!
    private var task: URLSessionWebSocketTask?
    private var closed = false

    init?(url: URL, protocols: [String], pin: String?, emit: @escaping Emit) {
        let scheme = url.scheme?.lowercased()
        if let pin {
            guard scheme == "wss", SPKI.isPin(pin) else { return nil }
        } else {
            let loopback = ["127.0.0.1", "localhost", "::1"].contains(url.host ?? "")
            guard scheme == "wss" || (scheme == "ws" && loopback) else { return nil }
        }
        self.pin = pin
        self.emit = emit
        super.init()
        let config = URLSessionConfiguration.ephemeral // 不留 cookie / 缓存
        config.waitsForConnectivity = false
        session = URLSession(configuration: config, delegate: self, delegateQueue: .main)
        task = session.webSocketTask(with: url, protocols: protocols)
        task?.maximumMessageSize = 16 << 20
        task?.resume()
    }

    func send(text: String?, data: Data?) {
        guard let task, !closed else { return }
        let message: URLSessionWebSocketTask.Message = data.map { .data($0) } ?? .string(text ?? "")
        task.send(message) { [weak self] error in
            if error != nil { self?.fail() }
        }
    }

    func close(code: Int, reason: String) {
        guard let task, !closed else { return }
        let c = URLSessionWebSocketTask.CloseCode(rawValue: code) ?? .normalClosure
        task.cancel(with: c, reason: reason.data(using: .utf8))
    }

    private func receive() {
        task?.receive { [weak self] result in
            guard let self, !self.closed else { return }
            switch result {
            case .success(.string(let s)):
                self.emit("message", ["text": s])
                self.receive()
            case .success(.data(let d)):
                self.emit("message", ["b64": d.base64EncodedString()])
                self.receive()
            case .success:
                self.receive()
            case .failure:
                self.fail()
            }
        }
    }

    private func fail() {
        guard !closed else { return }
        emit("error", [:])
        finish(code: 1006, reason: "", clean: false)
    }

    private func finish(code: Int, reason: String, clean: Bool) {
        guard !closed else { return }
        closed = true
        emit("close", ["code": code, "reason": reason, "wasClean": clean])
        session.invalidateAndCancel()
    }

    // MARK: URLSessionDelegate

    func urlSession(
        _ session: URLSession,
        didReceive challenge: URLAuthenticationChallenge,
        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        guard challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              let trust = challenge.protectionSpace.serverTrust
        else {
            completionHandler(.performDefaultHandling, nil)
            return
        }
        guard let pin else {
            completionHandler(.performDefaultHandling, nil) // 中继：系统校验
            return
        }
        guard let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate],
              let leaf = chain.first,
              let got = SPKI.sha256Hex(leaf),
              SPKI.equal(got, pin)
        else {
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }
        completionHandler(.useCredential, URLCredential(trust: trust))
    }

    // MARK: URLSessionWebSocketDelegate

    func urlSession(
        _ session: URLSession,
        webSocketTask: URLSessionWebSocketTask,
        didOpenWithProtocol protocol: String?
    ) {
        emit("open", ["protocol": `protocol` ?? ""])
        receive()
    }

    func urlSession(
        _ session: URLSession,
        webSocketTask: URLSessionWebSocketTask,
        didCloseWith closeCode: URLSessionWebSocketTask.CloseCode,
        reason: Data?
    ) {
        let r = reason.flatMap { String(data: $0, encoding: .utf8) } ?? ""
        finish(code: closeCode.rawValue, reason: r, clean: true)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        if error != nil { fail() } else { finish(code: 1006, reason: "", clean: false) }
    }
}
