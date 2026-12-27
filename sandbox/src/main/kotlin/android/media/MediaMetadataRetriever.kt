package android.media

/** Headless there's no media framework: setDataSource fails the way Android's does on an unreadable source. */
class MediaMetadataRetriever : AutoCloseable {
    @Suppress("UNUSED_PARAMETER")
    fun setDataSource(uri: String, headers: Map<String, String>?) {
        throw IllegalArgumentException("no media framework to read $uri")
    }

    @Suppress("UNUSED_PARAMETER")
    fun setDataSource(path: String) {
        throw IllegalArgumentException("no media framework to read $path")
    }

    @Suppress("UNUSED_PARAMETER")
    fun extractMetadata(keyCode: Int): String? = null

    fun release() {}

    override fun close() = release()

    companion object {
        const val METADATA_KEY_DURATION = 9
        const val METADATA_KEY_VIDEO_WIDTH = 18
        const val METADATA_KEY_VIDEO_HEIGHT = 19
        const val METADATA_KEY_BITRATE = 20
    }
}
