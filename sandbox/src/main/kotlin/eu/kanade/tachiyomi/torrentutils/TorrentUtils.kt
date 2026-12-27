// Adapted from Aniyomi (https://github.com/aniyomiorg/aniyomi), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package eu.kanade.tachiyomi.torrentutils

import eu.kanade.tachiyomi.torrentutils.model.TorrentInfo

/** @since extensions-lib 17. Aniyomi streams torrents through its TorrServer; Tsunagu has no torrent client. */
object TorrentUtils {
    @Suppress("UNUSED_PARAMETER")
    suspend fun getTorrentInfo(url: String, title: String): TorrentInfo = unsupported()

    @Deprecated("Only for extensions built against forks with a blocking getTorrentInfo", level = DeprecationLevel.HIDDEN)
    @JvmName("getTorrentInfo")
    @Suppress("UNUSED_PARAMETER")
    fun blockingGetTorrentInfo(url: String, title: String): TorrentInfo = unsupported()

    private fun unsupported(): Nothing = throw UnsupportedOperationException("Torrent sources need a torrent client, which Tsunagu doesn't have")
}
