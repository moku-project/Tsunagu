package tsunagu.source

import org.w3c.dom.Element
import java.io.ByteArrayInputStream
import java.net.URI
import java.util.Locale
import javax.xml.parsers.DocumentBuilderFactory
import kotlin.math.ceil

// A static DASH manifest as HLS media playlists: Aniyomi's hlsdash library rewraps fMP4 HLS this way, without the codecs browsers need for DASH.
internal class DashAsHls private constructor(private val root: Element, private val manifestUrl: String) {
    class Track(val playlist: String, val segments: List<String>)

    private class Segment(val url: String, val seconds: Double)

    val listsCodecs: Boolean = elements(root, "AdaptationSet").any { it.hasAttribute("codecs") } ||
        elements(root, "Representation").any { it.hasAttribute("codecs") }

    // The first representation of the first adaptation set of [type] ("video" or "audio", null for any), or null if its segments can't be listed.
    fun track(type: String?): Track? {
        val period = elements(root, "Period").firstOrNull() ?: return null
        val set = children(period, "AdaptationSet").firstOrNull { type == null || typeOf(it) == type } ?: return null
        val rep = children(set, "Representation").firstOrNull() ?: return null
        val base = listOf(root, period, set, rep).fold(manifestUrl) { acc, el -> children(el, "BaseURL").firstOrNull()?.let { resolve(acc, it.textContent.trim()) } ?: acc }

        val list = children(rep, "SegmentList").firstOrNull() ?: children(set, "SegmentList").firstOrNull()
        val template = children(rep, "SegmentTemplate").firstOrNull() ?: children(set, "SegmentTemplate").firstOrNull()
        val (init, segments) = when {
            list != null -> fromList(list, base)
            template != null -> fromTemplate(template, rep, base, isoSeconds(period.getAttribute("duration")) ?: isoSeconds(root.getAttribute("mediaPresentationDuration")))
            else -> null
        } ?: return null
        if (segments.isEmpty()) return null

        val playlist = buildString {
            appendLine("#EXTM3U")
            appendLine("#EXT-X-VERSION:7")
            appendLine("#EXT-X-TARGETDURATION:${ceil(segments.maxOf { it.seconds }).toInt()}")
            appendLine("#EXT-X-PLAYLIST-TYPE:VOD")
            appendLine("""#EXT-X-MAP:URI="$init"""")
            for (s in segments) {
                appendLine("#EXTINF:${"%.3f".format(Locale.ROOT, s.seconds)},")
                appendLine(s.url)
            }
            appendLine("#EXT-X-ENDLIST")
        }
        return Track(playlist, segments.map { it.url })
    }

    private fun fromList(list: Element, base: String): Pair<String, List<Segment>>? {
        val init = children(list, "Initialization").firstOrNull()?.getAttribute("sourceURL")?.takeIf { it.isNotEmpty() } ?: return null
        val urls = children(list, "SegmentURL").map { it.getAttribute("media") }
        if (urls.any { it.isEmpty() }) return null
        val timescale = list.getAttribute("timescale").toDoubleOrNull() ?: 1.0
        val durations = timeline(list)?.map { it.second / timescale }
            ?: list.getAttribute("duration").toDoubleOrNull()?.let { d -> List(urls.size) { d / timescale } }
            ?: return null
        if (durations.size != urls.size) return null
        return resolve(base, init) to urls.mapIndexed { i, url -> Segment(resolve(base, url), durations[i]) }
    }

    private fun fromTemplate(template: Element, rep: Element, base: String, totalSeconds: Double?): Pair<String, List<Segment>>? {
        val media = template.getAttribute("media").ifEmpty { return null }
        val init = template.getAttribute("initialization").ifEmpty { return null }
        val timescale = template.getAttribute("timescale").toDoubleOrNull() ?: 1.0
        val start = template.getAttribute("startNumber").toLongOrNull() ?: 1L
        val id = rep.getAttribute("id")
        val bandwidth = rep.getAttribute("bandwidth")
        // (time, duration) per segment, in timescale units.
        val slots = timeline(template) ?: run {
            val d = template.getAttribute("duration").toDoubleOrNull() ?: return null
            val total = totalSeconds ?: return null
            val count = ceil(total * timescale / d).toLong()
            (0 until count).map { it * d to d }
        }
        val segments = slots.mapIndexed { i, (t, d) -> Segment(resolve(base, fill(media, id, bandwidth, start + i, t.toLong())), d / timescale) }
        return resolve(base, fill(init, id, bandwidth, start, 0)) to segments
    }

    // A SegmentTimeline as (time, duration) pairs, or null without one; a repeat to the period's end isn't supported.
    private fun timeline(el: Element): List<Pair<Double, Double>>? {
        val timeline = children(el, "SegmentTimeline").firstOrNull() ?: return null
        var time = 0.0
        return children(timeline, "S").flatMap { s ->
            s.getAttribute("t").toDoubleOrNull()?.let { time = it }
            val d = s.getAttribute("d").toDoubleOrNull() ?: return null
            val repeat = s.getAttribute("r").toIntOrNull() ?: 0
            if (repeat < 0) return null
            List(repeat + 1) { (time to d).also { time += d } }
        }
    }

    private fun fill(template: String, id: String, bandwidth: String, number: Long, time: Long): String =
        templateVar.replace(template) { m ->
            val value = when (m.groupValues[1]) {
                "" -> return@replace "$"
                "RepresentationID" -> return@replace id
                "Bandwidth" -> bandwidth.toLongOrNull() ?: 0L
                "Number" -> number
                "Time" -> time
                else -> return@replace m.value
            }
            m.groupValues[2].takeIf { it.isNotEmpty() }?.let { String.format(Locale.ROOT, it, value) } ?: value.toString()
        }

    private fun typeOf(set: Element): String? =
        set.getAttribute("contentType").ifEmpty { null }
            ?: (set.getAttribute("mimeType").ifEmpty { children(set, "Representation").firstOrNull()?.getAttribute("mimeType") ?: "" })
                .substringBefore('/').ifEmpty { null }

    companion object {
        private val templateVar = Regex("""\$(RepresentationID|Number|Time|Bandwidth|)(%0\d+d)?\$""")
        private val isoDuration = Regex("""PT(?:([\d.]+)H)?(?:([\d.]+)M)?(?:([\d.]+)S)?""")

        fun parse(mpd: String, manifestUrl: String): DashAsHls? {
            val doc = runCatching {
                DocumentBuilderFactory.newInstance().apply {
                    setFeature("http://apache.org/xml/features/disallow-doctype-decl", true)
                }.newDocumentBuilder().parse(ByteArrayInputStream(mpd.toByteArray()))
            }.getOrNull() ?: return null
            val root = doc.documentElement.takeIf { it.localNameOrTag() == "MPD" } ?: return null
            if (root.getAttribute("type") == "dynamic") return null
            return DashAsHls(root, manifestUrl)
        }

        private fun isoSeconds(value: String): Double? {
            val m = isoDuration.matchEntire(value.trim()) ?: return null
            val (h, min, s) = m.destructured
            return (h.toDoubleOrNull() ?: 0.0) * 3600 + (min.toDoubleOrNull() ?: 0.0) * 60 + (s.toDoubleOrNull() ?: 0.0)
        }

        private fun Element.localNameOrTag() = localName ?: tagName.substringAfter(':')

        private fun children(el: Element, name: String): List<Element> {
            val nodes = el.childNodes
            return (0 until nodes.length).mapNotNull { nodes.item(it) as? Element }.filter { it.localNameOrTag() == name }
        }

        private fun elements(el: Element, name: String): List<Element> {
            val nodes = el.getElementsByTagName("*")
            return (0 until nodes.length).map { nodes.item(it) as Element }.filter { it.localNameOrTag() == name }
        }

        private fun resolve(base: String, ref: String): String = runCatching { URI(base).resolve(ref).toString() }.getOrDefault(ref)
    }
}
