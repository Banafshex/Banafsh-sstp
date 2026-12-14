package kittoku.osc.warp

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.ParcelFileDescriptor
import android.util.Log
import android.widget.Toast
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import kittoku.osc.R
import kittoku.osc.activity.MainActivity
import kittoku.osc.preference.OscPrefKey
import kittoku.osc.preference.accessor.getIntPrefValue
import kittoku.osc.preference.accessor.getStringPrefValue
import kittoku.osc.warp.mobile.Controller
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
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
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
 * Two rules shape the flow below, both from a failed attempt being silent:
 *
 *  - a connection is only called successful when a handshake came back *and*
 *    cdn-cgi/trace fetched through the tunnel agrees, so an endpoint that never
 *    answers is replaced by the next one instead of leaving a dead tunnel;
 *  - every step writes one line to [logFile], and a failure is shown as a toast
 *    and a notification that stays, because the foreground notification is
 *    removed the moment the service stops and would otherwise take the only
 *    explanation with it.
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

        private const val TAG = "BanafshWarp"
        private const val CHANNEL_ID = "WARP_STATUS"
        private const val NOTIFICATION_ID = 5

        // WARP's inside address and the resolver it hands out. The same values
        // the official client uses.
        private const val TUN_ADDRESS = "172.16.0.2"
        private const val TUN_DNS = "1.1.1.1"
        private const val TUN_MTU = 1280

        private const val TRACE_URL = "https://www.cloudflare.com/cdn-cgi/trace"
        private const val TRACE_ATTEMPTS = 4
        private const val TRACE_TIMEOUT_MS = 5000
        private const val ENDPOINT_LIMIT = 24
        private const val HANDSHAKE_WAIT_MS = 6000L
        // An attempt is one interface plus one handshake wait: six is enough to
        // cover the ports of a filtered network without making the user stare at
        // "connecting" for minutes.
        private const val MAX_ATTEMPTS = 6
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
    private val main = Handler(Looper.getMainLooper())
    private val active = AtomicBoolean(false)

    private var worker: Job? = null
    private var controller: Controller? = null
    private var session: Session? = null
    private var tun: ParcelFileDescriptor? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_DISCONNECT) {
            log("disconnect requested")
            shutdown(getString(R.string.bs_warp_disconnected))
            return START_NOT_STICKY
        }

        // A foreground service has to be announced before anything slow: the
        // registration below can take seconds and would otherwise be killed.
        startForeground(NOTIFICATION_ID, buildNotification(getString(R.string.bs_status_connecting), ongoing = true))

        if (worker?.isActive == true) {
            return START_STICKY
        }
        log("connect requested")
        worker = scope.launch { runTunnel() }
        return START_STICKY
    }

    /** The user revoked the VPN permission, or the system took the tunnel away. */
    override fun onRevoke() {
        log("VPN permission revoked")
        shutdown(getString(R.string.bs_warp_disconnected))
    }

    override fun onDestroy() {
        scope.cancel()
        closeTunnel()
        super.onDestroy()
    }

    // ---- the tunnel ------------------------------------------------------------------------------

    private suspend fun runTunnel() {
        active.set(true)
        // Not "running" until a session actually carries traffic: the home
        // screen and the tile read this flag.
        isRunning = false

        try {
            val vpnPermission = VpnService.prepare(this)
            if (vpnPermission != null) {
                // Without this the system call would return null later and the
                // failure would look like a broken tunnel instead of a missing
                // consent dialog.
                throw IllegalStateException(getString(R.string.bs_warp_permission))
            }

            val core = WarpCore.controller(warpDir().absolutePath)
            controller = core
            log("core ${WarpCore.bindingVersion()} at ${warpDir().absolutePath}")

            var registrationError: String? = null
            if (!WarpCore.registered(core)) {
                update(getString(R.string.bs_warp_registering))
                // Registration is an account, not a requirement: the WARP edge
                // answers any key pair, and the core falls back to Cloudflare's
                // public edge key when no device was ever registered. A blocked
                // registration API must not be the end of the attempt.
                runCatching { WarpCore.register(core, false) }
                    .onSuccess { log("registration finished: registered=${WarpCore.registered(core)}") }
                    .onFailure {
                        registrationError = it.message ?: it.javaClass.simpleName
                        log("registration failed, using the public edge key: $registrationError")
                    }
            }

            val country = countryPref()
            WarpCore.setCountry(core, country)
            log("wanted country: $country")

            val candidates = candidates(core)
            log("candidates: " + candidates.joinToString(", ") { it.address })
            if (candidates.isEmpty()) {
                throw IllegalStateException(getString(R.string.bs_warp_no_endpoint))
            }

            var best: Session? = null
            var bestTrace = WarpTrace.unknown
            var tried = 0

            for (candidate in candidates.take(MAX_ATTEMPTS)) {
                tried++
                if (!active.get()) return

                update(getString(R.string.bs_warp_connecting, candidate.label))
                log("trying ${candidate.address}")
                val live = open(core, candidate) ?: continue

                val trace = confirm(live, country)
                val handshook = trace != WarpTrace.unknown || parseWarpSessionStatus(live.status()).connected
                log("${candidate.address}: handshake=$handshook verdict=${trace.verdict} ${trace.reason}")

                if (!handshook) {
                    // Nothing came back: this edge is not carrying anything, and
                    // keeping the tunnel would show "connected" for a dead link.
                    runCatching { live.close() }
                    continue
                }

                if (best == null || trace.accepted) {
                    best?.let { runCatching { it.close() } }
                    best = live
                    bestTrace = trace
                } else {
                    runCatching { live.close() }
                }

                if (trace.accepted) break
            }

            // Nothing answered. Say how many were tried, and carry the
            // registration error along: on a filtered network that is usually
            // the real reason, and it is the difference between "try again" and
            // "this network blocks WARP".
            val live = best ?: throw IllegalStateException(
                getString(R.string.bs_warp_no_handshake, tried) +
                    (registrationError?.let { getString(R.string.bs_warp_register_note, it) } ?: "")
            )
            session = live
            isRunning = true

            update(
                if (bestTrace.accepted) {
                    getString(R.string.bs_warp_connected, bestTrace.loc.ifEmpty { "WARP" })
                } else {
                    getString(R.string.bs_warp_unverified, bestTrace.reason.ifEmpty { bestTrace.verdict })
                }
            )

            while (active.get()) {
                pollStats(live)
                delay(STATS_INTERVAL_MS)
            }
        } catch (t: Throwable) {
            if (active.get()) {
                fail(t.message ?: t.javaClass.simpleName, t)
            } else {
                shutdown(null)
            }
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
    private fun establishTunnel(): ParcelFileDescriptor {
        val builder = Builder()
            .setSession(getString(R.string.bs_warp_session))
            .addAddress(TUN_ADDRESS, 32)
            .addRoute("0.0.0.0", 0)
            .addDnsServer(TUN_DNS)
            .setMtu(TUN_MTU)
            .setBlocking(false)

        return builder.establish()
            ?: throw IllegalStateException(getString(R.string.bs_warp_no_tun))
    }

    /** Opens one tunnel over a fresh TUN, or null when the device refuses. */
    private fun open(core: Controller, candidate: WarpEndpoint): Session? {
        val descriptor = establishTunnel()
        tun = descriptor

        // detachFd hands the descriptor to Go: the VpnService must not close what
        // the device closes, or the number is reused for something else and the
        // tunnel dies later with a closed-socket error.
        val fd = descriptor.detachFd()
        // From here the descriptor is Go's; keeping the object around would only
        // invite a close() on something that was already handed over.
        tun = null
        return try {
            WarpCore.connect(core, fd, candidate.address, AndroidProtector()).also {
                log("session opened on ${candidate.address} (fd $fd)")
            }
        } catch (t: Throwable) {
            log("connect failed on ${candidate.address}: ${t.message}")
            null
        }
    }

    /**
     * Fetches cdn-cgi/trace through the tunnel and judges it in the core.
     *
     * The request is also the first packet: wireguard-go sends its initiation
     * when the device has something to carry, and a tunnel that just came up has
     * nothing else. That is why this loops with a short timeout instead of
     * waiting on the handshake alone — the wait and the traffic are the same
     * thing.
     */
    private suspend fun confirm(live: Session, country: String): WarpTrace {
        var last = WarpTrace.unknown
        val deadline = System.currentTimeMillis() + HANDSHAKE_WAIT_MS

        while (System.currentTimeMillis() < deadline && active.get()) {
            val body = fetchTrace()
            if (body != null) {
                last = parseWarpTrace(WarpCore.judgeTrace(body, country))
                if (last.accepted) {
                    return last
                }
            }
            if (parseWarpSessionStatus(live.status()).connected && body != null) {
                // Handshake done and an answer came back, but the verdict is not
                // "verified": no point spending the remaining time on it.
                return last
            }
            delay(1000)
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
            log("trace request failed: ${t.javaClass.simpleName}: ${t.message}")
            null
        } finally {
            connection?.disconnect()
        }
    }

    /**
     * The endpoints to try, best first.
     *
     * A server picked in the list wins when it is an address the core can dial
     * directly (the WARP list is a list of Cloudflare edges); otherwise the core
     * ranks its seed pool with real handshakes and this uses that order.
     */
    private fun candidates(core: Controller): List<WarpEndpoint> {
        val pinned = pinnedEndpoint()
        if (pinned != null) {
            log("pinned endpoint from the server list: ${pinned.address}")
            return listOf(pinned) + probed(core).filter { it.address != pinned.address }
        }
        return probed(core)
    }

    private fun pinnedEndpoint(): WarpEndpoint? {
        val prefs = androidx.preference.PreferenceManager.getDefaultSharedPreferences(this)
        val host = getStringPrefValue(OscPrefKey.HOME_HOSTNAME, prefs).trim()
        if (host.isEmpty()) return null

        // Only a literal IPv4 address: the SSTP/L2TP lists hold host names, and
        // dialing one of those as a WireGuard endpoint is never right.
        val parts = host.split('.')
        if (parts.size != 4) return null
        if (parts.any { part -> part.toIntOrNull()?.let { it in 0..255 } != true }) return null

        val port = getIntPrefValue(OscPrefKey.SSL_PORT, prefs)
        return WarpEndpoint(host, if (port in 1..65535) port else 2408, "", 0)
    }

    private fun probed(core: Controller): List<WarpEndpoint> {
        // A downloaded directory is better ranked (it knows colo and country),
        // but the seed pool is enough for a first run and needs no mirror.
        val directory = File(warpDir(), "warp_endpoints.json")
        val answer = if (directory.isFile) {
            runCatching { WarpCore.probeDirectory(core, directory.readText(), ENDPOINT_LIMIT) }.getOrNull()
        } else {
            null
        } ?: WarpCore.probeSeed(core, ENDPOINT_LIMIT)

        val alive = parseWarpEndpoints(answer)
        log("probe: ${alive.size} of $ENDPOINT_LIMIT endpoints answered a handshake")
        if (alive.isNotEmpty()) {
            return alive
        }

        // Silence from the probe is a hint, not a verdict: it ran from the same
        // network. The bundled edges are tried for real before giving up.
        val bundled = byPort(bundledEdges())
        log("probe found nothing, trying ${bundled.size} bundled edges directly")
        return bundled
    }

    /**
     * Round-robins the edges by port.
     *
     * A network that blocks WireGuard usually blocks the port, not the address:
     * listing all 2408 edges first would spend every attempt on the one port that
     * cannot work there, and never reach 500 or 4500.
     */
    private fun byPort(edges: List<WarpEndpoint>): List<WarpEndpoint> {
        val queues = edges.groupBy { it.port }.values.map { it.toMutableList() }
        val ordered = mutableListOf<WarpEndpoint>()
        while (ordered.size < edges.size) {
            var added = false
            for (queue in queues) {
                if (queue.isNotEmpty()) {
                    ordered += queue.removeAt(0)
                    added = true
                }
            }
            if (!added) break
        }
        return ordered
    }

    /** The edge list that ships inside the app, used when ranking finds nothing. */
    private fun bundledEdges(): List<WarpEndpoint> = runCatching {
        val text = resources.openRawResource(R.raw.servers_warp).bufferedReader().use { it.readText() }
        parseWarpEdgeList(text)
    }.getOrDefault(emptyList())

    private fun pollStats(live: Session) {
        val stats = parseWarpSessionStatus(live.status())
        if (stats.connected) {
            // Counters change every poll: they update the notification but stay
            // out of the log, which is meant to be read by a person.
            notifyQuietly(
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

    /** Normal stop: keeps a last line for the UI and takes the notification away. */
    private fun shutdown(message: String?) {
        active.set(false)
        if (message != null) {
            lastStatus = message
        }
        closeTunnel()
        worker?.cancel()
        stopForegroundCompat()
        scope.cancel()
        stopSelf()
    }

    /** Failure: the reason has to outlive the service, or it is pointless. */
    private fun fail(text: String, cause: Throwable?) {
        log("FAILED: $text" + (cause?.let { " (${it.javaClass.name})" } ?: ""))

        active.set(false)
        lastStatus = text
        main.post {
            runCatching { Toast.makeText(this, text, Toast.LENGTH_LONG).show() }
        }

        closeTunnel()
        worker?.cancel()
        stopForegroundCompat()

        // A plain notification, not the foreground one: it stays after stopSelf
        // so the message is still there when the user looks at the phone.
        runCatching { notificationManager().notify(NOTIFICATION_ID, buildNotification(text, ongoing = false)) }

        scope.cancel()
        stopSelf()
    }

    private fun stopForegroundCompat() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            stopForeground(STOP_FOREGROUND_REMOVE)
        } else {
            legacyStopForeground()
        }
    }

    @Suppress("DEPRECATION")
    private fun legacyStopForeground() {
        stopForeground(true)
    }

    // ---- plumbing --------------------------------------------------------------------------------

    private fun warpDir(): File = File(filesDir, "warp").apply { mkdirs() }

    /** Every step and every failure lands here; a bug report can quote it. */
    private fun log(line: String) {
        Log.i(TAG, line)
        runCatching {
            val stamp = SimpleDateFormat("MM-dd HH:mm:ss", Locale.US).format(Date())
            File(warpDir(), "warp.log").appendText("$stamp $line\n")
        }
    }

    private fun countryPref(): String {
        val ui = getSharedPreferences("banafsh_ui", Context.MODE_PRIVATE)
        return ui.getString("warp_country", null) ?: "auto"
    }

    private fun notifyQuietly(text: String) {
        lastStatus = text
        if (!active.get() && !isRunning) {
            return
        }
        runCatching {
            notificationManager().notify(NOTIFICATION_ID, buildNotification(text, ongoing = true))
        }
    }

    private fun update(text: String) {
        if (text == lastStatus && isRunning) {
            return
        }
        lastStatus = text
        if (!active.get() && !isRunning) {
            // Stopping: do not resurrect the notification.
            return
        }
        log(text)
        runCatching {
            notificationManager().notify(NOTIFICATION_ID, buildNotification(text, ongoing = true))
        }
    }

    private fun notificationManager(): NotificationManager =
        getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager

    private fun buildNotification(text: String, ongoing: Boolean): Notification {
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

        val builder = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_baseline_vpn_lock_24)
            .setContentTitle(getString(R.string.bs_protocol_warp))
            .setContentText(text)
            .setStyle(NotificationCompat.BigTextStyle().bigText(text))
            .setOnlyAlertOnce(true)
            .setOngoing(ongoing)
            .setAutoCancel(!ongoing)
            .setContentIntent(open)

        if (ongoing) {
            builder.addAction(0, getString(R.string.bs_warp_disconnect), stop)
        }
        return builder.build()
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
        return String.format(Locale.US, "%.1f %s", value, units[unit])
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
