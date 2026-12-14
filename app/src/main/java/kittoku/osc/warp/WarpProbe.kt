package kittoku.osc.warp

import android.content.Context
import kittoku.osc.warp.mobile.Controller
import java.io.File

/**
 * The WARP tester behind the server list.
 *
 * WARP's "servers" are Cloudflare's edge addresses and the only thing they speak
 * is UDP WireGuard, so the ping column is a real handshake done by the core
 * (through [WarpCore.probeEndpoint]) rather than a TCP connect. A TCP connect to
 * 2408 always fails, which is exactly what the list used to show for every edge.
 *
 * One controller is shared: each of them owns a key pair and a data directory,
 * and creating sixteen of them while sixteen threads test the list would be
 * wasteful and slow.
 */
internal object WarpProbe {

    private var shared: Controller? = null

    @Synchronized
    private fun controller(context: Context): Controller {
        shared?.let { return it }
        val dir = File(context.applicationContext.filesDir, "warp").apply { mkdirs() }
        return WarpCore.controller(dir.absolutePath).also { shared = it }
    }

    /** Round trip of one handshake in ms, or 0 when the edge did not answer. */
    fun test(context: Context, host: String, port: Int): Int {
        return runCatching {
            val answer = WarpCore.probeEndpoint(controller(context), "$host:$port")
            val handshake = parseWarpHandshake(answer)
            if (handshake.ok) handshake.rttMs.toInt().coerceAtLeast(1) else 0
        }.getOrDefault(0)
    }

    /** The reason of the last failed handshake, for the log and for support. */
    fun lastError(context: Context, host: String, port: Int): String {
        return runCatching {
            parseWarpHandshake(WarpCore.probeEndpoint(controller(context), "$host:$port")).error
        }.getOrDefault("")
    }
}
