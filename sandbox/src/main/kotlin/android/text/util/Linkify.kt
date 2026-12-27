package android.text.util

import android.text.Spannable
import android.text.Spanned
import android.text.style.URLSpan

object Linkify {
    const val WEB_URLS = 0x01
    const val EMAIL_ADDRESSES = 0x02
    const val PHONE_NUMBERS = 0x04
    const val MAP_ADDRESSES = 0x08
    const val ALL = 0x0f

    private val webUrl = Regex("""\b(?:https?://|www\.)[^\s<>"]*[^\s<>".,;:!?)\]']""", RegexOption.IGNORE_CASE)
    private val email = Regex("""\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b""")

    // Phone numbers and map addresses need a locale-aware parser; only web URLs and emails are linked.
    @JvmStatic
    fun addLinks(text: Spannable, mask: Int): Boolean {
        if (mask == 0) return false
        text.getSpans(0, text.length, URLSpan::class.java).forEach(text::removeSpan)
        val found = buildList {
            if (mask and WEB_URLS != 0) webUrl.findAll(text).forEach { add(it.range to if (it.value.startsWith("www.", ignoreCase = true)) "http://${it.value}" else it.value) }
            if (mask and EMAIL_ADDRESSES != 0) email.findAll(text).forEach { add(it.range to "mailto:${it.value}") }
        }.sortedWith(compareBy({ it.first.first }, { -it.first.count() }))
        // As Android's pruneOverlaps: of two overlapping matches the longer one stays.
        val kept = mutableListOf<Pair<IntRange, String>>()
        for (match in found) {
            val last = kept.lastOrNull()
            when {
                last == null || match.first.first > last.first.last -> kept += match
                match.first.last > last.first.last && match.first.count() > last.first.count() -> kept[kept.lastIndex] = match
            }
        }
        for ((range, url) in kept) text.setSpan(URLSpan(url), range.first, range.last + 1, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        return kept.isNotEmpty()
    }
}
