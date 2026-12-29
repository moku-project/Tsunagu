// Adapted from Aniyomi (https://github.com/aniyomiorg/aniyomi), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package eu.kanade.tachiyomi.animesource.model

import android.net.Uri
import kotlinx.serialization.json.JsonObject
import okhttp3.Headers

data class Video(
    var videoUrl: String = "",
    var videoTitle: String = "",
    var resolution: Int? = null,
    var bitrate: Int? = null,
    var headers: Headers? = null,
    var preferred: Boolean = false,
    var subtitleTracks: List<Track> = emptyList(),
    var audioTracks: List<Track> = emptyList(),
    var timestamps: List<TimeStamp> = emptyList(),
    var mpvArgs: List<Pair<String, String>> = emptyList(),
    var ffmpegStreamArgs: List<Pair<String, String>> = emptyList(),
    var ffmpegVideoArgs: List<Pair<String, String>> = emptyList(),
    var internalData: String = "",
    var initialized: Boolean = false,
    /** @since extensions-lib 17 */
    val memo: JsonObject = JsonObject(emptyMap()),
) {
    @Deprecated("Use videoTitle instead", ReplaceWith("videoTitle"))
    var quality: String
        get() = videoTitle
        set(value) { videoTitle = value }

    val url: String
        get() = videoPageUrl

    private var videoPageUrl: String = ""

    constructor(
        url: String,
        quality: String,
        videoUrl: String?,
        headers: Headers? = null,
        subtitleTracks: List<Track> = emptyList(),
        audioTracks: List<Track> = emptyList(),
    ) : this(
        videoTitle = quality,
        videoUrl = videoUrl ?: "null",
        headers = headers,
        subtitleTracks = subtitleTracks,
        audioTracks = audioTracks,
    ) {
        this.videoPageUrl = url
    }

    @Suppress("UNUSED_PARAMETER")
    constructor(
        url: String,
        quality: String,
        videoUrl: String?,
        uri: Uri? = null,
        headers: Headers? = null,
    ) : this(url, quality, videoUrl, headers)

    @Deprecated("Only for extensions-lib 16 binaries", level = DeprecationLevel.HIDDEN)
    constructor(
        videoUrl: String = "",
        videoTitle: String = "",
        resolution: Int? = null,
        bitrate: Int? = null,
        headers: Headers? = null,
        preferred: Boolean = false,
        subtitleTracks: List<Track> = emptyList(),
        audioTracks: List<Track> = emptyList(),
        timestamps: List<TimeStamp> = emptyList(),
        mpvArgs: List<Pair<String, String>> = emptyList(),
        ffmpegStreamArgs: List<Pair<String, String>> = emptyList(),
        ffmpegVideoArgs: List<Pair<String, String>> = emptyList(),
        internalData: String = "",
        initialized: Boolean = false,
    ) : this(
        videoUrl, videoTitle, resolution, bitrate, headers, preferred, subtitleTracks, audioTracks, timestamps,
        mpvArgs, ffmpegStreamArgs, ffmpegVideoArgs, internalData, initialized, JsonObject(emptyMap()),
    )

    @Deprecated("Only for extensions-lib 16 binaries", level = DeprecationLevel.HIDDEN)
    fun copy(
        videoUrl: String = this.videoUrl,
        videoTitle: String = this.videoTitle,
        resolution: Int? = this.resolution,
        bitrate: Int? = this.bitrate,
        headers: Headers? = this.headers,
        preferred: Boolean = this.preferred,
        subtitleTracks: List<Track> = this.subtitleTracks,
        audioTracks: List<Track> = this.audioTracks,
        timestamps: List<TimeStamp> = this.timestamps,
        mpvArgs: List<Pair<String, String>> = this.mpvArgs,
        ffmpegStreamArgs: List<Pair<String, String>> = this.ffmpegStreamArgs,
        ffmpegVideoArgs: List<Pair<String, String>> = this.ffmpegVideoArgs,
        internalData: String = this.internalData,
        initialized: Boolean = this.initialized,
    ): Video = copy(
        videoUrl, videoTitle, resolution, bitrate, headers, preferred, subtitleTracks, audioTracks, timestamps,
        mpvArgs, ffmpegStreamArgs, ffmpegVideoArgs, internalData, initialized, memo,
    )

    @Deprecated("Only for extensions-lib 14 binaries", level = DeprecationLevel.HIDDEN)
    fun copy(
        url: String,
        quality: String,
        videoUrl: String?,
        headers: Headers? = this.headers,
        subtitleTracks: List<Track> = this.subtitleTracks,
        audioTracks: List<Track> = this.audioTracks,
    ): Video = Video(url, quality, videoUrl, headers, subtitleTracks, audioTracks)

    /** @since extensions-lib 17 */
    fun usesHttpServer(): Boolean =
        localUrl.containsMatchIn(videoUrl) || audioTracks.any { localUrl.containsMatchIn(it.url) } || subtitleTracks.any { localUrl.containsMatchIn(it.url) }

    /** @since extensions-lib 17 */
    fun copyHttpServer(port: Int): Video {
        val newHost = "http://${HttpServer.LOOPBACK}:$port"
        return copy(
            videoUrl = localUrl.replace(videoUrl, newHost),
            subtitleTracks = subtitleTracks.map { it.copy(url = localUrl.replace(it.url, newHost)) },
            audioTracks = audioTracks.map { it.copy(url = localUrl.replace(it.url, newHost)) },
        ).also { it.videoPageUrl = videoPageUrl }
    }

    companion object {
        const val MPV_ARGS_TAG = "ANIYOMI_MPV_ARGS"
        private val localUrl = Regex("""http://localhost:1(?!\d)""")
    }
}

data class Track(val url: String, val lang: String)

/** [start] and [end] are in seconds, as in extensions-lib 16. */
data class TimeStamp(
    val start: Double,
    val end: Double,
    val name: String,
    val type: ChapterType = ChapterType.Other,
)

enum class ChapterType {
    Opening,
    Ending,
    Recap,
    MixedOp,
    Other,
}
