package kittoku.osc.warp

import kittoku.osc.warp.mobile.Controller
import kittoku.osc.warp.mobile.Mobile
import kittoku.osc.warp.mobile.Protector
import kittoku.osc.warp.mobile.Session

/**
 * The Go core of WARP reaches the app as a gomobile AAR (`app/libs/warp-core.aar`,
 * built by `.github/workflows/main.yml` from `warp-core/mobile`).
 *
 * The AAR is not committed: it is a build product of the Go module, and keeping
 * it out of git is what lets the core stay a normal Go module with its tests.
 * That also means the generated classes only exist while the AAR is present, so
 * this file is the single place that touches them — nothing else in the app may
 * reference `Mobile`, `Controller` or `Session` directly. When the AAR is
 * missing, Gradle fails here with a name that says why, instead of a mysterious
 * "unresolved reference" somewhere in the UI.
 *
 * `-javapkg=kittoku.osc.warp` puts the generated classes in
 * `kittoku.osc.warp.mobile`: primitives in, JSON strings out.
 */
internal object WarpCore {
    /** Binding version, so a stale AAR inside an APK is visible in one line. */
    fun bindingVersion(): String = Mobile.version()

    /** True when the native core is present and answers. */
    fun available(): Boolean = runCatching { bindingVersion().isNotEmpty() }.getOrDefault(false)

    /** Opens the core over the directory where identity and device are stored. */
    // gomobile renders Go's New as new_: `new` is a Java keyword, and the
    // generator appends an underscore instead of inventing a name.
    fun controller(dataDir: String): Controller = Mobile.new_(dataDir)

    fun status(controller: Controller): String = controller.status()

    fun registered(controller: Controller): Boolean = parseWarpRegistered(status(controller))

    fun register(controller: Controller, force: Boolean): String = controller.register(force)

    fun setCountry(controller: Controller, code: String) = controller.setCountry(code)

    /** Ranks the built-in seed pool with real handshakes; no directory needed. */
    fun probeSeed(controller: Controller, limit: Int): String = controller.probeSeed(limit.toLong())

    /** Ranks a downloaded endpoint directory the app already holds. */
    fun probeDirectory(controller: Controller, directory: String, limit: Int): String =
        controller.probeDirectory(directory.toByteArray(Charsets.UTF_8), limit.toLong())

    /**
     * Wraps an established TUN descriptor and points it at one endpoint.
     *
     * The descriptor must already be detached from its ParcelFileDescriptor:
     * ownership passes to the native device, which closes it with the session.
     */
    fun connect(controller: Controller, fd: Int, endpoint: String, protector: Protector): Session =
        controller.connect(fd, endpoint, protector)

    /**
     * One real WireGuard handshake against "ip:port".
     *
     * This is the only honest test for a WARP edge: the port speaks UDP
     * WireGuard, so a TCP connect reports every edge as dead.
     */
    fun probeEndpoint(controller: Controller, address: String): String =
        controller.probeEndpoint(address)

    /** Judges a trace body fetched through the VPN; never assumes a country. */
    fun judgeTrace(body: String, want: String): String = Mobile.judgeTrace(body, want)
}
