package ai.nomi.phone

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

// 连接信息（设备 token、中继密钥、地址、证书固定值）的存储：AES-256-GCM 的密钥生成在 Android Keystore 里、
// 不可导出（有 StrongBox / TEE 时在硬件里），SharedPreferences 里只有 iv + 密文。
//   - 只有桥允许的那一个键（nomi.mobilecp.v1）能写进来；没有供应商 API Key / CLI 令牌；
//   - allowBackup=false + data_extraction_rules：密文不随备份迁走（换手机就重新配对，旧设备在电脑上撤销）。
class SecureStore(context: Context) {
    companion object {
        const val ALIAS = "ai.nomi.phone.mobilecp"
        val ALLOWED_KEYS = setOf("nomi.mobilecp.v1")
        private const val PREFS = "nomi_secure"
    }

    private val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    private fun key(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build(),
        )
        return gen.generateKey()
    }

    fun get(k: String): String? {
        if (k !in ALLOWED_KEYS) return null
        val blob = prefs.getString(k, null) ?: return null
        return try {
            val raw = Base64.decode(blob, Base64.NO_WRAP)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, raw, 0, 12))
            String(cipher.doFinal(raw, 12, raw.size - 12), Charsets.UTF_8)
        } catch (e: Exception) {
            null // 密钥丢了（例如系统清掉了 Keystore）：当作没配对，重新配对即可
        }
    }

    fun set(k: String, v: String) {
        if (k !in ALLOWED_KEYS) return
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val iv = cipher.iv
        val ct = cipher.doFinal(v.toByteArray(Charsets.UTF_8))
        prefs.edit().putString(k, Base64.encodeToString(iv + ct, Base64.NO_WRAP)).apply()
    }

    fun remove(k: String) {
        if (k !in ALLOWED_KEYS) return
        prefs.edit().remove(k).apply()
    }

    fun snapshot(): Map<String, String> =
        ALLOWED_KEYS.mapNotNull { k -> get(k)?.let { k to it } }.toMap()
}
