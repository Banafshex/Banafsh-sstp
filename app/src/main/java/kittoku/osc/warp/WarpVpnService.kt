package kittoku.osc.warp

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import kittoku.osc.R
import kittoku.osc.activity.MainActivity
import kittoku.osc.warp.mobile.Protector
import kittoku.osc.warp.mobile.Session
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.atomic.AtomicBoolean

/**
 * The Android half of a WARP tunnel: the VpnService owns the interface, the Go
 * core owns the WireGuard device behind it.
 *
 * The split is forced by the platform. Only a VpnService can create a TUN
 * interface and only it can exempt a socket from its own routing, so the
 * interface, the routes, the DNS server and the protect() callback live here.
 * Everything that decides what to connect to and what a trace answer means lives
 * in the Go core, where it can be tested without a phone.
 *
 * Country claims are deliberately conservative: the tunnel can be up while the
 * exit country is unconfirmed, and then the notification says so instead of
 * showing a flag it cannot back with `cdn-cgi/trace`.
 */
internal class WarpVpnService : VpnService() {

    companion object {
        const val ACTION_CONNECT = "kittoku.osc.warp.connect"
        const val ACTION_DISCONNECT = "kittoku.osc.warp.disconnect"

        /** For the home screen and the protocol switch: is a WARP tunnel up? */
        @Volatile
        var isRunning: Boolean = false
            private set

        /** Last line shown in the notification; the UI reads it when it needs one. */
        @Volatile
        var lastStatus: String = ""
            private set

        private const val CHANNEL_ID = "WARP_STATUS"
        private const val NOTIFICATION_ID = 5

        // WARP's inside address. The same value the core uses for its packets,
        // and the one the official client is handed.
        private const val TUN_ADDRESS = "172.16.0.2"
        private const val TUN_DNS = "1.1.1.1"
        private const val TUN_MTU = 1280

        private const val TRACE_URL = "https://www.cloudflare.com/cdn-cgi/trace"
        private const val TRACE_ATTEMPTS = 5
        private const val TRACE_TIMEOUT_MS = 8000
        private const val ENDPOINT_LIMIT = 6
        private const val STATS_INTERVAL_MS = 2000L

        /** Starts the tunnel from anywhere in the app. */
        fun connect(context: Context) {
            ContextCompat.startForegroundService(
                context.applicationContext,
                Intent(context.applicationContext, WarpVpnService::class.java).setAction(ACTION_CONNECT),
            )
        }

        fun disconnect(context: Context) {
            context.applicationContext.startService(
                Intent(context.applicationContext, WarpVpnService::class.java).setAction(ACTION_DISCONNECT),
            )
        }
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val active = AtomicBoolean(false)

    private var worker: Job? = null
    private var controller: kittoku.osc.warp.mobile.Controller? = null
    private var session: Session? = null
    private var tun: ParcelFileDescriptor? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_DISCONNECT) {
            stopTunnel(getString(R.string.bs_warp_disconnected))
            return START_NOT_STICKY
        }

        startForeground(NOTIFICATION_ID, buildNotification(getString(R.string.bs_status_connecting)))

        if (worker?.isActive == true) {
            return START_STICKY
        }
        worker = scope.launch { runTunnel() }
        return START_STICKY
    }

    /** The user revoked the VPN permission, or the system took the tunnel away. */
    override fun onRevoke() {
        stopTunnel(getString(R.string.bs_warp_disconnected))
    }

    override fun onDestroy() {
        scope.cancel()
        closeTunnel()
        super.onDestroy()
    }

    // ---- the tunnel ------------------------------------------------------------------------------

    private suspend fun runTunnel() {
        active.set(true)
        isRunning = true

        try {
            val core = WarpCore.controller(warpDir().absolutePath)
            controller = core

            if (!WarpCore.registered(core)) {
                update(getString(R.string.bs_warp_registering))
                WarpCore.register(core, false)
            }

            val country = countryPref()
            WarpCore.setCountry(core, country)

            update(getString(R.string.bs_warp_probing))
            val endpoint = chooseEndpoint(core)
                ?: throw IllegalStateException(getString(R.string.bs_warp_no_endpoint))

            update(getString(R.string.bs_warp_connecting, endpoint.label))
            val descriptor = establishTunnel()
                ?: throw IllegalStateException(getString(R.string.bs_warp_no_tun))
            tun = descriptor

            // detachFd hands the descriptor to Go: the VpnService must not close
            // what the device will close, or the number is reused for something
            // else and the tunnel dies with a closed-socket error much later.
            val live = WarpCore.connect(core, descriptor.detachFd(), endpoint.address, AndroidProtector())
            session = live

            val trace = confirmThroughTunnel(live, country)
            update(
                if (trace.accepted) {
                    getString(R.string.bs_warp_connected, trace.loc.ifEmpty { endpoint.label })
                } else {
                    getString(R.string.bs_warp_unverified, trace.reason.ifEmpty { trace.verdict })
                }
            )

            while (active.get()) {
                pollStats(live)
                delay(STATS_INTERVAL_MS)
            }
        } catch (t: Throwable) {
            if (active.get()) {
                update(getString(R.string.bs_warp_failed, t.message ?: t.javaClass.simpleName))
            }
            stopTunnel(null)
        }
    }

    /**
     * Builds the interface other apps' traffic goes into.
     *
     * Our own app is deliberately *inside* the VPN: the trace check has to leave
     * through the tunnel, and only a request that does can prove `warp=on`. The
     * WireGuard socket is kept out of it by [AndroidProtector] instead, which is
     * why the core protects every socket the device opens.
     */
    private fun establishTunnel(): ParcelFileDescriptor? {
        val builder = Builder()
            .setSession(getString(R.string.bs_warp_session))
            .addAddress(TUN_ADDRESS, 32)
            .addRoute("0.0.0.0", 0)
            .addDnsServer(TUN_DNS)
            .setMtu(TUN_MTU)
            .setBlocking(false)

        return builder.establish()
    }

    private fun chooseEndpoint(core: kittoku.osc.warp.mobile.Controller): WarpEndpoint? {
        // A downloaded directory is better ranked (it knows colo and country),
        // but the seed pool is enough for a first run and needs no mirror.
        val directory = File(warpDir(), "warp_endpoints.json")
        val answer = if (directory.isFile) {
            runCatching { WarpCore.probeDirectory(core, directory.readText(), ENDPOINT_LIMIT) }.getOrNull()
        } else {
            null
        } ?: WarpCore.probeSeed(core, ENDPOINT_LIMIT)

        return parseWarpEndpoints(answer).firstOrNull()
    }

    /**
     * Fetches cdn-cgi/trace through the tunnel and judges it in the core.
     *
     * The request is also what starts the handshake: wireguard-go sends its
     * initiation with the first packet, and the first packet is this one. That is
     * why the attempts are spaced out instead of being one long timeout.
     */
    private suspend fun confirmThroughTunnel(live: Session, country: String): WarpTrace {
        var last = WarpTrace.unknown
        repeat(TRACE_ATTEMPTS) {
            val body = fetchTrace()
            if (body != null) {
                last = parseWarpTrace(WarpCore.judgeTrace(body, country))
                if (last.accepted) {
                    return last
                }
            }
            if (!active.get()) {
                return last
            }
            delay(1500)
        }
        return last
    }

    private fun fetchTrace(): String? {
        var connection: HttpURLConnection? = null
        return try {
            val opened = URL(TRACE_URL).openConnection() as HttpURLConnection
            connection = opened
            opened.connectTimeout = TRACE_TIMEOUT_MS
            opened.readTimeout = TRACE_TIMEOUT_MS
            opened.requestMethod = "GET"
            opened.useCaches = false
            opened.setRequestProperty("User-Agent", "banafsh-warp/1")
            opened.setRequestProperty("Cache-Control", "no-cache")

            if (opened.responseCode != HttpURLConnection.HTTP_OK) {
                null
            } else {
                opened.inputStream.bufferedReader().use { it.readText().take(8192) }
            }
        } catch (t: Throwable) {
            null
        } finally {
            connection?.disconnect()
        }
    }

    private fun pollStats(live: Session) {
        val stats = parseWarpSessionStatus(live.status())
        if (stats.connected) {
            update(
                getString(
                    R.string.bs_warp_traffic,
                    formatBytes(stats.rxBytes),
                    formatBytes(stats.txBytes),
                )
            )
        }
    }

    private fun closeTunnel() {
        active.set(false)
        session?.let { runCatching { it.close() } }
        session = null
        // The descriptor belongs to the device once it was detached; only an
        // established-but-never-attached one still needs closing.
        tun?.let { runCatching { it.close() } }
        tun = null
        controller = null
        isRunning = false
    }

    private fun stopTunnel(message: String?) {
        active.set(false)
        if (message != null) {
            lastStatus = message
        }
        closeTunnel()
        worker?.cancel()
        scope.cancel()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            stopForeground(STOP_FOREGROUND_REMOVE)
        } else {
            legacyStopForeground()
        }
        stopSelf()
    }

    // ---- plumbing --------------------------------------------------------------------------------

    @Suppress("DEPRECATION")
    private fun legacyStopForeground() {
        stopForeground(true)
    }

    private fun warpDir(): File = File(filesDir, "warp").apply { mkdirs() }

    private fun countryPref(): String {
        val ui = getSharedPreferences("banafsh_ui", Context.MODE_PRIVATE)
        return ui.getString("warp_country", null) ?: "auto"
    }

    private fun update(text: String) {
        lastStatus = text
        if (!active.get() && !isRunning) {
            // Stopping: do not resurrect the notification.
            return
        }
        runCatching {
            notificationManager().notify(NOTIFICATION_ID, buildNotification(text))
        }
    }

    private fun notificationManager(): NotificationManager =
        getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager

    private fun buildNotification(text: String): Notification {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            NotificationChannel(
                CHANNEL_ID,
                getString(R.string.bs_channel_status),
                NotificationManager.IMPORTANCE_LOW,
            ).also { notificationManager().createNotificationChannel(it) }
        }

        val open = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val stop = PendingIntent.getService(
            this,
            1,
            Intent(this, WarpVpnService::class.java).setAction(ACTION_DISCONNECT),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_baseline_vpn_lock_24)
            .setContentTitle(getString(R.string.bs_protocol_warp))
            .setContentText(text)
            .setOnlyAlertOnce(true)
            .setOngoing(true)
            .setContentIntent(open)
            .addAction(0, getString(R.string.bs_warp_disconnect), stop)
            .build()
    }

    private fun formatBytes(bytes: Long): String {
        if (bytes < 1024) return "$bytes B"
        val units = arrayOf("KB", "MB", "GB", "TB")
        var value = bytes.toDouble() / 1024
        var unit = 0
        while (value >= 1024 && unit < units.lastIndex) {
            value /= 1024
            unit++
        }
        return String.format("%.1f %s", value, units[unit])
    }

    /**
     * VpnService.protect, handed to the core so every socket the WireGuard
     * device opens is exempt from the interface this service just created.
     *
     * Without it the tunnel's own handshake packets are routed into the tunnel,
     * which encapsulates them and never completes a handshake.
     */
    private inner class AndroidProtector : Protector {
        override fun protect(fd: Int): Boolean = runCatching { this@WarpVpnService.protect(fd) }
            .getOrDefault(false)
    }
}
