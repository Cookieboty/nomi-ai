package ai.nomi.phone

import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import java.net.URI
import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLContext
import javax.net.ssl.X509TrustManager

// 外壳原生拨的一条 WebSocket（OkHttp），事件交回桥（native-bridge.js 的 _socket）。
//   - pin 不为 null：直连电脑。只认叶子证书公钥 SHA-256(SPKI DER) 等于 pin 的那台（X509Certificate.publicKey.encoded
//     就是 SPKI DER，与桌面端 tls.go 的 TLSPin 同一个值）；固定值替代主机名校验（电脑的地址常是局域网 IP）。
//     对不上就在 TLS 握手里失败，WebSocket 不会打开。
//   - pin 为 null：经中继。系统根证书 + 主机名正常校验；只允许 wss（回环地址上的 ws 留给本机调试）。
class PinnedSocket private constructor(
    private val ws: WebSocket,
) {
    fun send(text: String?, bytes: ByteArray?) {
        if (bytes != null) ws.send(bytes.toByteString()) else ws.send(text ?: "")
    }

    fun close(code: Int, reason: String) {
        if (!ws.close(code, reason)) ws.cancel()
    }

    fun cancel() = ws.cancel()

    companion object {
        private val PIN = Regex("^[0-9a-f]{64}$")
        private val relayClient: OkHttpClient by lazy {
            OkHttpClient.Builder().pingInterval(25, TimeUnit.SECONDS).build()
        }

        fun spkiSha256(cert: X509Certificate): String =
            MessageDigest.getInstance("SHA-256").digest(cert.publicKey.encoded).joinToString("") { "%02x".format(it) }

        private fun pinnedClient(pin: String): OkHttpClient {
            val tm = object : X509TrustManager {
                override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String) =
                    throw CertificateException("client certificates are not used")

                override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) {
                    val leaf = chain.firstOrNull() ?: throw CertificateException("no certificate")
                    val got = spkiSha256(leaf)
                    if (!MessageDigest.isEqual(got.toByteArray(), pin.toByteArray())) {
                        throw CertificateException("certificate pin mismatch")
                    }
                }

                override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
            }
            val ssl = SSLContext.getInstance("TLS").apply { init(null, arrayOf(tm), null) }
            return relayClient.newBuilder()
                .sslSocketFactory(ssl.socketFactory, tm)
                .hostnameVerifier { _, _ -> true } // 只在上面的固定值校验通过之后才会走到这里
                .build()
        }

        // emit(type, payload)：open {protocol} / message {text|b64} / error / close {code, reason, wasClean}
        fun open(
            url: String,
            protocols: List<String>,
            pin: String?,
            emit: (String, Map<String, Any>) -> Unit,
        ): PinnedSocket? {
            val u = try { URI(url) } catch (e: Exception) { return null }
            val scheme = u.scheme?.lowercase()
            val client = if (pin != null) {
                if (scheme != "wss" || !PIN.matches(pin)) return null
                pinnedClient(pin)
            } else {
                val loopback = u.host in setOf("127.0.0.1", "localhost", "::1", "[::1]")
                if (scheme != "wss" && !(scheme == "ws" && loopback)) return null
                relayClient
            }
            val req = Request.Builder().url(url.replaceFirst(Regex("^ws"), "http")).apply {
                if (protocols.isNotEmpty()) header("Sec-WebSocket-Protocol", protocols.joinToString(", "))
            }.build()
            var done = false
            val listener = object : WebSocketListener() {
                override fun onOpen(webSocket: WebSocket, response: Response) {
                    val chosen = response.header("Sec-WebSocket-Protocol") ?: ""
                    if (protocols.isNotEmpty() && chosen !in protocols) {
                        webSocket.cancel() // 服务端选了一个我们没提议的子协议
                        return
                    }
                    emit("open", mapOf("protocol" to chosen))
                }

                override fun onMessage(webSocket: WebSocket, text: String) = emit("message", mapOf("text" to text))

                override fun onMessage(webSocket: WebSocket, bytes: ByteString) =
                    emit("message", mapOf("b64" to bytes.base64()))

                override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                    webSocket.close(code, null)
                }

                override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                    if (done) return
                    done = true
                    emit("close", mapOf("code" to code, "reason" to reason, "wasClean" to true))
                }

                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                    if (done) return
                    done = true
                    emit("error", emptyMap())
                    emit("close", mapOf("code" to 1006, "reason" to "", "wasClean" to false))
                }
            }
            return PinnedSocket(client.newWebSocket(req, listener))
        }
    }
}
