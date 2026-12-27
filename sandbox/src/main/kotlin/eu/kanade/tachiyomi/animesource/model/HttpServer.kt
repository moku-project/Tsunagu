// Adapted from Aniyomi (https://github.com/aniyomiorg/aniyomi), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package eu.kanade.tachiyomi.animesource.model

import fi.iki.elonen.NanoHTTPD

/** @since extensions-lib 17. A local server a source streams videos through; the host starts and stops it. */
open class HttpServer : NanoHTTPD(LOOPBACK, 0) {
    val url: String
        get() = "http://$LOOPBACK:$listeningPort"

    companion object {
        const val PLACEHOLDER_URL = "http://localhost:1"

        // Never on the network: it serves whatever the extension fetches.
        private const val LOOPBACK = "127.0.0.1"
    }
}
