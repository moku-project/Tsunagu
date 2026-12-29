// Adapted from Aniyomi (https://github.com/aniyomiorg/aniyomi), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package eu.kanade.tachiyomi.animesource.model

import android.util.Log
import fi.iki.elonen.NanoHTTPD

/** @since extensions-lib 17 */
open class HttpServer : NanoHTTPD(LOOPBACK, 0) {
    // Aniyomi says localhost, but that may resolve to ::1 and Tsunagu only proxies loopback by IP.
    val url: String
        get() = "http://$LOOPBACK:$listeningPort"

    @Volatile
    private var running = false

    fun isRunning(): Boolean = running

    override fun start() {
        try {
            super.start()
            running = true
        } catch (e: Exception) {
            Log.d("HttpServer", "Failed to start http server", e)
        }
    }

    override fun stop() {
        super.stop()
        running = false
    }

    companion object {
        const val PLACEHOLDER_URL = "http://localhost:1"

        // Never on the network: it serves whatever the extension fetches.
        internal const val LOOPBACK = "127.0.0.1"
    }
}
