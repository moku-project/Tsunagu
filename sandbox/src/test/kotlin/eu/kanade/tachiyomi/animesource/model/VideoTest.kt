package eu.kanade.tachiyomi.animesource.model

import kotlin.test.Test
import kotlin.test.assertEquals

class VideoTest {
    @Test
    fun `a local server's video points at the address it listens on`() {
        val video = Video(
            videoUrl = "http://localhost:1/master.m3u8",
            audioTracks = listOf(Track("http://localhost:1/audio.m3u8", "English")),
        )
        val served = video.copyHttpServer(41234)
        assertEquals("http://127.0.0.1:41234/master.m3u8", served.videoUrl)
        assertEquals("http://127.0.0.1:41234/audio.m3u8", served.audioTracks.single().url)
    }
}
