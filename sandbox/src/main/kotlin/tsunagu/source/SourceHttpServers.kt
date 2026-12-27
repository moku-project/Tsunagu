package tsunagu.source

import eu.kanade.tachiyomi.animesource.model.HttpServer
import eu.kanade.tachiyomi.animesource.model.Track
import eu.kanade.tachiyomi.animesource.model.Video
import eu.kanade.tachiyomi.animesource.online.AnimeHttpSource
import java.util.concurrent.ConcurrentHashMap

/** The local servers lib 17 sources stream through: one per source, started on first use, stopped on unload. */
object SourceHttpServers {
    private val servers = ConcurrentHashMap<Long, HttpServer>()
    private val placeholder = Regex("""http://localhost:1(?!\d)""")

    fun usesServer(video: Video): Boolean = video.urls().any { placeholder.containsMatchIn(it) }

    /** Points [video] at the source's running server; throws if the source has none or it can't start. */
    fun localize(source: AnimeHttpSource, video: Video) {
        val base = serverOf(source).url
        video.videoUrl = placeholder.replace(video.videoUrl, base)
        video.subtitleTracks = video.subtitleTracks.map { it.on(base) }
        video.audioTracks = video.audioTracks.map { it.on(base) }
    }

    fun stop(sourceId: Long) {
        servers.remove(sourceId)?.stop()
    }

    private fun serverOf(source: AnimeHttpSource): HttpServer =
        servers.compute(source.id) { _, running ->
            running?.takeIf { it.isAlive }
                ?: (source.createHttpServer() ?: throw IllegalStateException("source has no http server")).apply { start() }
        }!!

    private fun Video.urls() = sequenceOf(videoUrl) + subtitleTracks.map { it.url } + audioTracks.map { it.url }

    private fun Track.on(base: String) = copy(url = placeholder.replace(url, base))
}
