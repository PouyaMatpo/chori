package dev.choriconnect.chori_connect

import android.app.Activity
import android.content.Intent
import android.net.VpnService
import android.system.Os
import androidx.core.content.FileProvider
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel
import java.io.File
import java.util.concurrent.Executors

class MainActivity : FlutterActivity() {
    companion object {
        private const val CHANNEL = "dev.choriconnect/bridge"
        private const val VPN_REQ_CODE = 4201
    }

    private val bridgeExecutor = Executors.newSingleThreadExecutor()
    private var pendingVpnResult: MethodChannel.Result? = null
    private var pendingRequestJson: String? = null

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, CHANNEL)
            .setMethodCallHandler { call, result ->
                when (call.method) {
                    "startDaemon" -> {
                        val dataDir = File(filesDir, "chori-connect").absolutePath
                        bridgeExecutor.execute {
                            try {
                                Os.setenv("CHORI_DATA_DIR", dataDir, true)
                                val meta = MobileBridge.startDaemon(applicationContext)
                                runOnUiThread { result.success(meta) }
                            } catch (e: Throwable) {
                                runOnUiThread {
                                    result.error(
                                        "DAEMON_ERR",
                                        e.message ?: e.javaClass.simpleName,
                                        null
                                    )
                                }
                            }
                        }
                    }

                    "getFilesDir" -> result.success(filesDir.absolutePath)

                    "connectVpn" -> {
                        val reqJson = call.argument<String>("requestJson")
                        if (reqJson.isNullOrBlank()) {
                            result.error("ARG_ERR", "Missing requestJson", null)
                            return@setMethodCallHandler
                        }
                        val prepIntent = VpnService.prepare(this)
                        if (prepIntent != null) {
                            pendingVpnResult = result
                            pendingRequestJson = reqJson
                            startActivityForResult(prepIntent, VPN_REQ_CODE)
                        } else {
                            startVpnServiceAndReply(reqJson, result)
                        }
                    }

                    "disconnectVpn" -> {
                        ChoriVpnService.stop(this)
                        result.success(true)
                    }

                    "installApk" -> {
                        try {
                            val apk = File(call.argument<String>("path")!!)
                            val uri = FileProvider.getUriForFile(this, "$packageName.updates", apk)
                            startActivity(
                                Intent(Intent.ACTION_VIEW)
                                    .setDataAndType(uri, "application/vnd.android.package-archive")
                                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                            )
                            result.success(true)
                        } catch (e: Exception) {
                            result.error("INSTALL_ERR", e.message, null)
                        }
                    }

                    else -> result.notImplemented()
                }
            }
    }

    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == VPN_REQ_CODE) {
            val res = pendingVpnResult
            val req = pendingRequestJson
            pendingVpnResult = null
            pendingRequestJson = null
            if (res == null || req == null) return
            if (resultCode == Activity.RESULT_OK) {
                startVpnServiceAndReply(req, res)
            } else {
                res.error("VPN_DENIED", "User declined Android VPN permission", null)
            }
        }
    }

    override fun onDestroy() {
        bridgeExecutor.shutdown()
        super.onDestroy()
    }

    private fun startVpnServiceAndReply(reqJson: String, result: MethodChannel.Result) {
        try {
            val statusJson = ChoriVpnService.start(this, reqJson)
            result.success(statusJson)
        } catch (e: Exception) {
            result.error("VPN_ERR", e.message, null)
        }
    }
}

/**
 * Reflection-safe wrapper over gomobile-generated `mobile.Mobile` (packaged in libs/chori_core.aar).
 */
object MobileBridge {
    private val mobileClass: Class<*> by lazy {
        Class.forName("mobile.Mobile")
    }

    fun startDaemon(ctx: android.content.Context): String {
        val m = mobileClass.getMethod("startDaemon")
        return m.invoke(null) as String
    }

    fun connectWithRequestJson(reqJson: String): String {
        val m = mobileClass.getMethod("connectWithRequestJSON", String::class.java)
        return m.invoke(null, reqJson) as String
    }

    fun disconnect() {
        val m = mobileClass.getMethod("disconnect")
        m.invoke(null)
    }

    fun registerProtector(vpnService: VpnService) {
        val protectorIface = Class.forName("mobile.SocketProtector")
        val proxy = java.lang.reflect.Proxy.newProxyInstance(
            protectorIface.classLoader,
            arrayOf(protectorIface)
        ) { _, method, args ->
            if (method.name == "protect" && args != null && args.isNotEmpty()) {
                val fd = (args[0] as Number).toInt()
                vpnService.protect(fd)
            } else {
                false
            }
        }
        val m = mobileClass.getMethod("setSocketProtector", protectorIface)
        m.invoke(null, proxy)
    }
}
