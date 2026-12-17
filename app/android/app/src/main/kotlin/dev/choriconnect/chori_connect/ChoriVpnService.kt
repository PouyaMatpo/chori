package dev.choriconnect.chori_connect

import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.net.ProxyInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import android.system.Os
import androidx.core.app.NotificationCompat
import org.json.JSONObject
import java.io.File
import java.util.concurrent.Executors

class ChoriVpnService : VpnService() {
    companion object {
        private const val CHANNEL_ID = "chori_vpn"
        private const val NOTIF_ID = 1001
        private const val ACTION_START = "dev.choriconnect.START"
        private const val ACTION_STOP = "dev.choriconnect.STOP"
        private const val EXTRA_REQ = "req_json"

        @Volatile
        private var lastStatusJson: String = """{"connected":false,"platform":"android"}"""

        fun start(context: Context, reqJson: String): String {
            val intent = Intent(context, ChoriVpnService::class.java).apply {
                action = ACTION_START
                putExtra(EXTRA_REQ, reqJson)
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
            return JSONObject(reqJson).let { req ->
                JSONObject().apply {
                    put("connected", true)
                    put("mode", req.optString("mode", "tun"))
                    put("activeChainId", req.optString("chainId", ""))
                    put("socksPort", req.optInt("socksPort", 10808))
                    put("httpPort", req.optInt("socksPort", 10808))
                    put("dnsThroughProxy", true)
                    put("isElevated", true)
                    put("platform", "android")
                }.toString()
            }
        }

        fun stop(context: Context) {
            val intent = Intent(context, ChoriVpnService::class.java).apply {
                action = ACTION_STOP
            }
            context.startService(intent)
        }
    }

    private val vpnExecutor = Executors.newSingleThreadExecutor()

    @Volatile
    private var tunPfd: ParcelFileDescriptor? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                vpnExecutor.execute {
                    teardown()
                    stopSelf()
                }
                return START_NOT_STICKY
            }

            ACTION_START -> {
                val reqJson = intent.getStringExtra(EXTRA_REQ)
                if (reqJson == null) {
                    stopSelf()
                    return START_NOT_STICKY
                }
                startForegroundNotification()
                val dataDir = File(filesDir, "chori-connect").absolutePath
                vpnExecutor.execute {
                    try {
                        Os.setenv("CHORI_DATA_DIR", dataDir, true)
                        MobileBridge.registerProtector(this)
                        val req = JSONObject(reqJson)
                        val mode = req.optString("mode", "tun")
                        val socksPort = req.optInt("socksPort", 10808)
                        val dnsServer = req.optString("dnsServer", "1.1.1.1").ifBlank { "1.1.1.1" }

                        val builder = Builder()
                            .setSession("Chori Connect")
                            .setMtu(1500)
                            .addDisallowedApplication(packageName)

                        if (mode == "tun") {
                            builder
                                .addAddress("172.19.0.1", 30)
                                .addRoute("0.0.0.0", 0)
                                .addDnsServer(dnsServer)
                                .addDnsServer("8.8.8.8")
                            tunPfd = builder.establish()
                            val fd = tunPfd?.fd ?: throw IllegalStateException("VpnService.establish() returned null")
                            req.put("tunFd", fd)
                        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                            // System Proxy mode on Android 10+: expose local mixed proxy + bind HTTP proxy on VPN profile
                            builder
                                .addAddress("172.19.0.1", 30)
                                .setHttpProxy(ProxyInfo.buildDirectProxy("127.0.0.1", socksPort))
                            tunPfd = builder.establish()
                        }

                        lastStatusJson = MobileBridge.connectWithRequestJson(req.toString())
                    } catch (_: Throwable) {
                        teardown()
                        stopSelf()
                    }
                }
                return START_NOT_STICKY
            }
        }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        vpnExecutor.shutdownNow()
        teardown()
        super.onDestroy()
    }

    private fun teardown() {
        try {
            MobileBridge.disconnect()
        } catch (_: Exception) {}
        try {
            tunPfd?.close()
        } catch (_: Exception) {}
        tunPfd = null
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            stopForeground(STOP_FOREGROUND_REMOVE)
        } else {
            @Suppress("DEPRECATION")
            stopForeground(true)
        }
    }

    private fun startForegroundNotification() {
        val nm = getSystemService(NotificationManager::class.java)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val ch = NotificationChannel(
                CHANNEL_ID,
                "Chori Connect Tunnel",
                NotificationManager.IMPORTANCE_LOW
            )
            nm.createNotificationChannel(ch)
        }
        val notif = NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle("Chori Connect")
            .setContentText("Proxy chain tunnel active (DNS tunneled)")
            .setSmallIcon(android.R.drawable.stat_sys_vp_phone_call)
            .setOngoing(true)
            .build()
        startForeground(NOTIF_ID, notif)
    }
}
