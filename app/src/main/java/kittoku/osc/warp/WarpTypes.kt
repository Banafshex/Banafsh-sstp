package kittoku.osc.warp

import org.json.JSONObject

/**
 * One ranked WARP endpoint, as the Go core reports it.
 *
 * A row only exists if the edge answered a real handshake from this device, so
 * "in this list" already means "reachable right now". [country] and [rttMs] are
 * measurements, not claims about the exit.
 */
internal data class WarpEndpoint(val ip: String, val port: Int, val country: String, val rttMs: Long) {
    val address: String get() = "$ip:$port"

    val label: String
        get() = if (country.isNotEmpty()) "$country · $ip" else ip
}

/**
 * What cdn-cgi/trace said through the tunnel, plus the core's verdict.
 *
 * Nothing here is inferred: [verdict] is "verified" only when the answer left
 * through WARP and (when a country was wanted) `loc` matched it. Any other
 * verdict means the screen must not name a country.
 */
internal data class WarpTrace(
    val loc: String,
    val colo: String,
    val warp: String,
    val ip: String,
    val verdict: String,
    val reason: String,
) {
    val accepted: Boolean get() = verdict == "verified"

    companion object {
        val unknown = WarpTrace("", "", "", "", "unknown", "")
    }
}

/** The live counters the core reads from wireguard-go's own device state. */
internal data class WarpSessionStatus(
    val connected: Boolean,
    val uptimeMs: Long,
    val handshakeAgeMs: Long,
    val rxBytes: Long,
    val txBytes: Long,
    val endpoint: String,
)

internal fun parseWarpEndpoints(json: String): List<WarpEndpoint> {
    return runCatching {
        val alive = JSONObject(json).optJSONArray("alive") ?: return emptyList()
        (0 until alive.length()).mapNotNull { index ->
            val row = alive.optJSONObject(index) ?: return@mapNotNull null
            val ip = row.optString("ip")
            val port = row.optInt("port")
            if (ip.isEmpty() || port <= 0) {
                null
            } else {
                WarpEndpoint(ip, port, row.optString("country"), row.optLong("rtt_ms"))
            }
        }
    }.getOrDefault(emptyList())
}

internal fun parseWarpTrace(json: String): WarpTrace {
    val answer = runCatching { JSONObject(json) }.getOrNull() ?: return WarpTrace.unknown
    val verdict = answer.optJSONObject("verdict")
    return WarpTrace(
        loc = answer.optString("loc"),
        colo = answer.optString("colo"),
        warp = answer.optString("warp"),
        ip = answer.optString("ip"),
        verdict = verdict?.optString("verdict") ?: "unknown",
        reason = verdict?.optString("reason").orEmpty(),
    )
}

internal fun parseWarpSessionStatus(json: String): WarpSessionStatus {
    val answer = runCatching { JSONObject(json) }.getOrNull()
        ?: return WarpSessionStatus(false, 0, 0, 0, 0, "")
    return WarpSessionStatus(
        connected = answer.optBoolean("connected"),
        uptimeMs = answer.optLong("uptime_ms"),
        handshakeAgeMs = answer.optLong("handshake_age_ms"),
        rxBytes = answer.optLong("rx_bytes"),
        txBytes = answer.optLong("tx_bytes"),
        endpoint = answer.optString("endpoint"),
    )
}

/** One handshake answer from the core: the L0 check the WARP list shows. */
internal data class WarpHandshake(val ok: Boolean, val rttMs: Long, val error: String)

internal fun parseWarpHandshake(json: String): WarpHandshake {
    val answer = runCatching { JSONObject(json) }.getOrNull()
        ?: return WarpHandshake(false, 0, "unreadable answer")
    return WarpHandshake(answer.optBoolean("ok"), answer.optLong("rtt_ms"), answer.optString("error"))
}

/**
 * The bundled Cloudflare edge list, same shape as the other services' lists.
 *
 * It is the fallback when the ranking finds nothing: a handshake is the only
 * honest test for an edge, so trying them directly beats giving up on the word
 * of a probe that ran from the same blocked network.
 */
internal fun parseWarpEdgeList(json: String): List<WarpEndpoint> {
    return runCatching {
        val array = org.json.JSONArray(json)
        (0 until array.length()).mapNotNull { index ->
            val row = array.optJSONObject(index) ?: return@mapNotNull null
            val ip = row.optString("ip").ifEmpty { row.optString("host") }
            val port = row.optInt("port")
            if (ip.isEmpty() || port <= 0) null else WarpEndpoint(ip, port, row.optString("country"), 0)
        }
    }.getOrDefault(emptyList())
}

internal fun parseWarpRegistered(json: String): Boolean =
    runCatching { JSONObject(json).optBoolean("registered") }.getOrDefault(false)
