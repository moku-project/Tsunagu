package tsunagu.source

import com.sun.net.httpserver.HttpServer
import eu.kanade.tachiyomi.animesource.model.Track
import eu.kanade.tachiyomi.animesource.model.Video
import okhttp3.Headers
import okhttp3.OkHttpClient
import okhttp3.Request
import java.net.InetSocketAddress
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class HlsStreamsTest {
    private val files = mutableMapOf<String, String>()
    private val origin = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0).apply {
        createContext("/") { ex ->
            val body = files[ex.requestURI.path]?.toByteArray()
            ex.sendResponseHeaders(if (body == null) 404 else 200, body?.size?.toLong() ?: -1)
            ex.responseBody.use { if (body != null) it.write(body) }
        }
        start()
    }
    private val base = "http://127.0.0.1:${origin.address.port}"
    private val client = OkHttpClient()

    @AfterTest
    fun stop() = origin.stop(0)

    private fun get(url: String) = client.newCall(Request.Builder().url(url).build()).execute().use { it.body.string() }

    private fun prepare(url: String, vararg audio: Track) =
        HlsStreams.prepare(client, Headers.headersOf(), Video(videoUrl = url, audioTracks = audio.toList()))

    private fun mpd(vararg sets: String) =
        """<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static"><Period>${sets.joinToString("")}</Period></MPD>"""

    private fun set(type: String, track: String, codecs: String = "") =
        """<AdaptationSet mimeType="$type/mp4"$codecs><Representation id="$type"><SegmentList timescale="1000">""" +
            """<SegmentTimeline><S d="4000" r="1"/><S d="1500"/></SegmentTimeline><Initialization sourceURL="$base/$track/init"/>""" +
            """<SegmentURL media="$base/$track/0"/><SegmentURL media="$track/1"/><SegmentURL media="$base/$track/2"/></SegmentList></Representation></AdaptationSet>"""

    private fun masterLines(video: Video): List<String> = get(video.videoUrl).lines().filter { it.isNotEmpty() }

    @Test
    fun `separate HLS audio is joined to its video in a master`() {
        files["/video.m3u8"] = "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4,\n0.m4s\n#EXT-X-ENDLIST\n"
        files["/en.jpg"] = "#EXTM3U\n#EXT-X-MAP:URI=\"a.mp4\"\n#EXTINF:4,\na0.m4s\n#EXT-X-ENDLIST\n"
        files["/ja.jpg"] = files["/en.jpg"]!!
        val video = prepare("$base/video.m3u8", Track("$base/en.jpg", "English"), Track("$base/ja.jpg", "English"))
        assertEquals(
            listOf(
                "#EXTM3U",
                """#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",NAME="English",DEFAULT=YES,AUTOSELECT=YES,URI="$base/en.jpg"""",
                """#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",NAME="English 2",DEFAULT=NO,AUTOSELECT=YES,URI="$base/ja.jpg"""",
                """#EXT-X-STREAM-INF:BANDWIDTH=5000000,AUDIO="audio"""",
                "$base/video.m3u8",
            ),
            masterLines(video),
        )
        assertTrue(video.audioTracks.isEmpty())
    }

    @Test
    fun `DASH segment lists with separate DASH audio become HLS playlists`() {
        files["/v.mpd"] = mpd(set("video", "v"))
        // As hlsdash writes an audio-only playlist whose segments vary in length: a template, labelled as video.
        files["/a.mpd"] = mpd(
            """<AdaptationSet mimeType="video/mp4"><Representation id="video"><SegmentTemplate timescale="1000" startNumber="0" """ +
                """initialization="$base/a/init" media="$base/a/${'$'}Number%03d${'$'}"><SegmentTimeline><S t="0" d="4011"/><S d="3989" r="1"/>""" +
                """</SegmentTimeline></SegmentTemplate></Representation></AdaptationSet>""",
        )
        val master = masterLines(prepare("$base/v.mpd", Track("$base/a.mpd", "English")))
        assertEquals("""#EXT-X-STREAM-INF:BANDWIDTH=5000000,AUDIO="audio"""", master[2])
        assertEquals(
            listOf(
                "#EXTM3U", "#EXT-X-VERSION:7", "#EXT-X-TARGETDURATION:4", "#EXT-X-PLAYLIST-TYPE:VOD",
                """#EXT-X-MAP:URI="$base/v/init"""",
                "#EXTINF:4.000,", "$base/v/0", "#EXTINF:4.000,", "$base/v/1", "#EXTINF:1.500,", "$base/v/2",
                "#EXT-X-ENDLIST", "",
            ),
            get(master[3]).lines(),
        )
        val audioUri = Regex("""URI="([^"]+)"""").find(master[1])!!.groupValues[1]
        assertEquals(
            listOf(
                """#EXT-X-MAP:URI="$base/a/init"""",
                "#EXTINF:4.011,", "$base/a/000", "#EXTINF:3.989,", "$base/a/001", "#EXTINF:3.989,", "$base/a/002",
            ),
            get(audioUri).lines().drop(4).take(7),
        )
    }

    @Test
    fun `codec-less DASH with its own audio plays as HLS without separate tracks`() {
        files["/own.mpd"] = mpd(set("video", "v"), set("audio", "a"))
        val master = masterLines(prepare("$base/own.mpd"))
        assertTrue(master[1].startsWith("""#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",NAME="Audio 1""""))
    }

    @Test
    fun `streams that already play are left as they are`() {
        files["/codecs.mpd"] = mpd(set("video", "v", """ codecs="avc1.64001f""""))
        files["/muxed.mpd"] = mpd(set("video", "m"), set("audio", "m"))
        files["/master.m3u8"] = "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nvideo.m3u8\n"
        assertEquals("$base/codecs.mpd", prepare("$base/codecs.mpd").videoUrl)
        assertEquals("$base/muxed.mpd", prepare("$base/muxed.mpd").videoUrl)
        assertEquals("$base/master.m3u8", prepare("$base/master.m3u8", Track("$base/en.jpg", "English")).videoUrl)
        assertEquals("$base/plain.m3u8", prepare("$base/plain.m3u8").videoUrl)
    }
}
