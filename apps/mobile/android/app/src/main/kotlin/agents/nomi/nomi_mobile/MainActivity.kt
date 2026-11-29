package agents.nomi.nomi_mobile

import android.content.Context
import android.net.wifi.WifiManager
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel

// The only native code: many Android devices drop incoming multicast unless the app holds a
// WifiManager.MulticastLock, so mDNS rediscovery takes the lock just for the length of one lookup.
class MainActivity : FlutterActivity() {
    private var lock: WifiManager.MulticastLock? = null

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "nomi/multicast").setMethodCallHandler { call, result ->
            when (call.method) {
                "acquire" -> {
                    val wifi = applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager?
                    if (lock == null && wifi != null) {
                        lock = wifi.createMulticastLock("nomi-mdns").apply { setReferenceCounted(false) }
                    }
                    lock?.acquire()
                    result.success(lock != null)
                }
                "release" -> {
                    lock?.takeIf { it.isHeld }?.release()
                    result.success(true)
                }
                else -> result.notImplemented()
            }
        }
    }

    override fun onDestroy() {
        lock?.takeIf { it.isHeld }?.release()
        super.onDestroy()
    }
}
