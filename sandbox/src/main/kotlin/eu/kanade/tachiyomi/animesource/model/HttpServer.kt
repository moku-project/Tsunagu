// Adapted from Aniyomi (https://github.com/aniyomiorg/aniyomi), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package eu.kanade.tachiyomi.animesource.model

// Only for linking: without NanoHTTPD and createHttpServer, extensions use their own proxy.
abstract class HttpServer {
    val listeningPort: Int get() = -1
}
