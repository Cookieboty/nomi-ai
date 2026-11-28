package ai.nomi.phone

import android.annotation.SuppressLint
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.util.Base64
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import androidx.activity.ComponentActivity
import androidx.webkit.JavaScriptReplyProxy
import androidx.webkit.ScriptHandler
import androidx.webkit.WebMessageCompat
import androidx.webkit.WebViewAssetLoader
import androidx.webkit.WebViewClientCompat
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import org.json.JSONArray
import org.json.JSONObject

// 外壳的唯一界面：一个 WebView，经 WebViewAssetLoader 从 assets/web 打开打包进来的 PWA
// （https://appassets.androidplatform.net/assets/web/index.html——安全上下文，WebCrypto 与 ES 模块都可用）。
// 页面与外壳之间只有 native-bridge.js 定义的那几条消息，且只对外壳自己的来源开放：
//   addDocumentStartJavaScript 注入初值、addWebMessageListener 收消息（不用 addJavascriptInterface）。
// 不是第二个编辑器 / 终端；会话、工具、文件与 CLI 登录都留在电脑上。
class MainActivity : ComponentActivity() {
    companion object {
        const val ORIGIN = "https://appassets.androidplatform.net"
        const val START = "$ORIGIN/assets/web/index.html"
    }

    private lateinit var web: WebView
    private lateinit var store: SecureStore
    private val sockets = HashMap<Int, PinnedSocket>()
    private var initScript: ScriptHandler? = null
    private val pendingPairLinks = ArrayList<String>()
    private var loaded = false

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = SecureStore(this)
        // 必需的 WebView 能力：没有就不启动（不退回到不受来源限制的 addJavascriptInterface）
        check(
            WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER) &&
                WebViewFeature.isFeatureSupported(WebViewFeature.DOCUMENT_START_SCRIPT),
        ) { "this Android System WebView is too old for Nomi" }

        val assets = WebViewAssetLoader.Builder()
            .addPathHandler("/assets/", WebViewAssetLoader.AssetsPathHandler(this))
            .build()
        web = WebView(this)
        web.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true // 界面缓存（不是凭据）留在 WebView 的 localStorage
            allowFileAccess = false
            allowContentAccess = false
            setGeolocationEnabled(false)
        }
        web.webViewClient = object : WebViewClientCompat() {
            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? =
                if (request.url.toString().startsWith("$ORIGIN/")) assets.shouldInterceptRequest(request.url) else null

            // 页面只能待在外壳自己的来源里；别的导航一律拒绝
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean =
                !request.url.toString().startsWith("$ORIGIN/assets/web/")

            override fun onPageFinished(view: WebView, url: String) {
                loaded = true
                val links = ArrayList(pendingPairLinks)
                pendingPairLinks.clear()
                links.forEach(::deliverPairLink)
            }
        }
        WebViewCompat.addWebMessageListener(web, "NomiAndroid", setOf(ORIGIN)) {
                _: WebView, message: WebMessageCompat, _: Uri, isMainFrame: Boolean, _: JavaScriptReplyProxy ->
            if (isMainFrame) message.data?.let(::onMessage)
        }
        setContentView(web)
        loadShell()
        handleIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleIntent(intent)
    }

    override fun onDestroy() {
        sockets.values.forEach { it.cancel() }
        sockets.clear()
        web.destroy()
        super.onDestroy()
    }

    // 每次加载前重新注入 Keystore 里的那一条（读完桥就把全局变量删掉，见 native-bridge.js）
    private fun loadShell() {
        initScript?.remove()
        val init = JSONObject().put("platform", "android").put("secure", JSONObject(store.snapshot()))
        initScript = WebViewCompat.addDocumentStartJavaScript(web, "window.__nomiNativeInit = $init;", setOf(ORIGIN))
        loaded = false
        web.loadUrl(START)
    }

    private fun handleIntent(intent: Intent?) {
        val data = intent?.data ?: return
        if (data.scheme != "nomi-phone") return
        val href = data.toString()
        if (loaded) deliverPairLink(href) else pendingPairLinks.add(href)
    }

    private fun deliverPairLink(href: String) {
        call("window.nomiNative && window.nomiNative._pairLink(${JSONObject.quote(href)})")
    }

    private fun onMessage(raw: String) {
        val m = try { JSONObject(raw) } catch (e: Exception) { return }
        when (m.optString("op")) {
            "secure.set" -> store.set(m.optString("key"), m.optString("value"))
            "secure.remove" -> store.remove(m.optString("key"))
            "ws.open" -> open(m)
            "ws.send" -> {
                val s = sockets[m.optInt("id")] ?: return
                if (m.has("text")) s.send(m.getString("text"), null)
                else s.send(null, Base64.decode(m.optString("b64"), Base64.DEFAULT))
            }
            "ws.close" -> sockets[m.optInt("id")]?.close(m.optInt("code", 1000), m.optString("reason"))
        }
    }

    private fun open(m: JSONObject) {
        val id = m.optInt("id")
        val url = m.optString("url")
        val arr = m.optJSONArray("protocols") ?: JSONArray()
        val protocols = (0 until arr.length()).map { arr.getString(it) }
        val pin = if (m.isNull("pin")) null else m.optString("pin") // null：经中继
        val emit: (String, Map<String, Any>) -> Unit = { type, payload ->
            runOnUiThread {
                if (type == "close") sockets.remove(id)
                call("window.nomiNative._socket($id, ${JSONObject.quote(type)}, ${JSONObject(payload)})")
            }
        }
        val sock = PinnedSocket.open(url, protocols, pin, emit)
        if (sock == null) {
            emit("error", emptyMap())
            emit("close", mapOf("code" to 1015, "reason" to "refused", "wasClean" to false))
            return
        }
        sockets[id] = sock
    }

    private fun call(js: String) = web.evaluateJavascript(js, null)
}
