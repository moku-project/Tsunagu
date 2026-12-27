package tsunagu.source

import eu.kanade.tachiyomi.animesource.model.HttpServer
import eu.kanade.tachiyomi.animesource.model.Video
import eu.kanade.tachiyomi.animesource.online.AnimeHttpSource
import tsunagu.registry.ExtensionRegistry
import java.util.concurrent.ConcurrentHashMap

/** The local servers lib 17 sources stream through: one per source, started on first use, stopped on unload. */
object SourceHttpServers {
    private val servers = ConcurrentHashMap<Long, HttpServer>()

    @Volatile
    private var registry: ExtensionRegistry? = null

    fun bind(extensionRegistry: ExtensionRegistry) {
        registry = extensionRegistry
    }

    fun localize(source: AnimeHttpSource, video: Video): Video =
        if (video.usesHttpServer()) video.copyHttpServer(serverOf(source).listeningPort) else video

    fun stop(sourceId: Long) {
        servers.remove(sourceId)?.stop()
    }

    // The registry drops a source before stopping its server, so a resolve finishing late can't start one again.
    private fun serverOf(source: AnimeHttpSource): HttpServer =
        servers.compute(source.id) { _, running ->
            check(registry?.holds(source) == true) { "source was unloaded" }
            running?.takeIf { it.isRunning() }
                ?: checkNotNull(source.createHttpServer()) { "source has no http server" }
                    .apply { start() }
                    .also { check(it.isRunning()) { "source's http server didn't start" } }
        }!!
}
