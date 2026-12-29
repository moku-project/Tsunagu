package tsunagu.source

import eu.kanade.tachiyomi.animesource.model.Track
import eu.kanade.tachiyomi.animesource.model.Video
import eu.kanade.tachiyomi.network.GET
import fi.iki.elonen.NanoHTTPD
import okhttp3.Headers
import okhttp3.OkHttpClient
import java.io.IOException
import java.util.UUID

// Serves videos as HLS that browser players can take: Aniyomi's separate audio tracks joined in a master, codec-less DASH rewritten.
object HlsStreams : NanoHTTPD("127.0.0.1", 0) {
    private val playlists = object : LinkedHashMap<String, String>(64, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, String>?) = size > 512
    }

    // The video as it is when it already plays, else pointed at a master that does.
    fun prepare(client: OkHttpClient, headers: Headers, video: Video): Video {
        val audio = video.audioTracks.filter { it.url.isNotBlank() && it.url != video.videoUrl }
        if (audio.isEmpty() && !video.videoUrl.substringBefore('?').endsWith(".mpd", ignoreCase = true)) return video
        val body = fetch(client, headers, video.videoUrl) ?: return video

        val variant: String
        val renditions = mutableListOf<Pair<String, String>>()
        if (body.trimStart().startsWith("#EXTM3U")) {
            // A master can't be another master's variant.
            if (audio.isEmpty() || "#EXT-X-STREAM-INF" in body) return video
            variant = video.videoUrl
        } else {
            val dash = DashAsHls.parse(body, video.videoUrl) ?: return video
            if (audio.isEmpty() && dash.listsCodecs) return video
            val videoTrack = dash.track("video") ?: return video
            dash.track("audio")?.let { own ->
                // Audio sharing the video's segments is muxed into them; its playlist can't stand alone.
                if (own.segments == videoTrack.segments) return video
                if (audio.isEmpty()) renditions += "" to store(own.playlist)
            }
            variant = store(videoTrack.playlist)
        }
        for (track in audio) renditions += track.lang to (mediaPlaylist(client, headers, track) ?: return video)
        if (renditions.isEmpty() && variant == video.videoUrl) return video

        video.videoUrl = if (renditions.isEmpty()) variant else store(master(variant, renditions))
        video.audioTracks = emptyList()
        return video
    }

    private fun mediaPlaylist(client: OkHttpClient, headers: Headers, track: Track): String? {
        val body = fetch(client, headers, track.url) ?: return null
        if (body.trimStart().startsWith("#EXTM3U")) return track.url.takeIf { "#EXT-X-STREAM-INF" !in body }
        val dash = DashAsHls.parse(body, track.url) ?: return null
        // hlsdash labels an audio-only playlist as its video.
        return (dash.track("audio") ?: dash.track(null))?.let { store(it.playlist) }
    }

    private fun fetch(client: OkHttpClient, headers: Headers, url: String): String? = try {
        client.newCall(GET(url, headers)).execute().use { if (it.isSuccessful) it.body.string() else null }
    } catch (_: IOException) {
        null
    } catch (_: IllegalArgumentException) {
        null
    }

    private fun master(variant: String, renditions: List<Pair<String, String>>): String = buildString {
        appendLine("#EXTM3U")
        val names = HashSet<String>()
        renditions.forEachIndexed { i, (lang, url) ->
            val label = lang.replace('"', '\'').trim()
            // HLS requires each rendition's NAME to be unique.
            val name = label.takeIf { it.isNotEmpty() && names.add(it) } ?: "${label.ifEmpty { "Audio" }} ${i + 1}".also(names::add)
            appendLine("""#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",NAME="$name",DEFAULT=${if (i == 0) "YES" else "NO"},AUTOSELECT=YES,URI="$url"""")
        }
        // BANDWIDTH is required, though with one variant there's nothing for a player to compare it against.
        appendLine("""#EXT-X-STREAM-INF:BANDWIDTH=$NOMINAL_BANDWIDTH,AUDIO="audio"""")
        appendLine(variant)
    }

    @Synchronized
    private fun store(playlist: String): String {
        if (!isAlive) start(SOCKET_READ_TIMEOUT, true)
        val id = UUID.nameUUIDFromBytes(playlist.toByteArray()).toString()
        playlists[id] = playlist
        return "http://127.0.0.1:$listeningPort/$id.m3u8"
    }

    override fun serve(session: IHTTPSession): Response {
        val playlist = synchronized(this) { playlists[session.uri.trim('/').removeSuffix(".m3u8")] }
            ?: return newFixedLengthResponse(Response.Status.NOT_FOUND, MIME_PLAINTEXT, "Not Found")
        return newFixedLengthResponse(Response.Status.OK, "application/vnd.apple.mpegurl", playlist)
    }

    private const val NOMINAL_BANDWIDTH = 5_000_000
}
