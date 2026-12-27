package android.text

import android.graphics.Typeface
import android.text.style.StyleSpan
import android.text.style.URLSpan
import android.text.style.UnderlineSpan
import org.jsoup.Jsoup
import org.jsoup.nodes.Element
import org.jsoup.nodes.Node
import org.jsoup.nodes.TextNode

object Html {
    const val FROM_HTML_MODE_LEGACY = 0x00
    const val FROM_HTML_SEPARATOR_LINE_BREAK_PARAGRAPH = 0x01
    const val FROM_HTML_SEPARATOR_LINE_BREAK_HEADING = 0x02
    const val FROM_HTML_SEPARATOR_LINE_BREAK_LIST_ITEM = 0x04
    const val FROM_HTML_SEPARATOR_LINE_BREAK_LIST = 0x08
    const val FROM_HTML_SEPARATOR_LINE_BREAK_DIV = 0x10
    const val FROM_HTML_SEPARATOR_LINE_BREAK_BLOCKQUOTE = 0x20
    const val FROM_HTML_MODE_COMPACT = 0x3f
    const val FROM_HTML_OPTION_USE_CSS_COLORS = 0x100

    private val headings = setOf("h1", "h2", "h3", "h4", "h5", "h6")

    @Deprecated("Use fromHtml(String, Int)")
    @JvmStatic
    fun fromHtml(source: String): Spanned = fromHtml(source, FROM_HTML_MODE_LEGACY)

    @JvmStatic
    fun fromHtml(source: String, flags: Int): Spanned {
        val out = StringBuilder()
        val spans = mutableListOf<Triple<Any, Int, Int>>()

        // A block ends its line, then leaves a blank one unless flags ask for a single line break.
        fun breakBlock(separator: Int) {
            val wanted = if (flags and separator != 0) 1 else 2
            val have = out.length - out.trimEnd('\n').length
            if (out.isNotEmpty()) repeat((wanted - have).coerceAtLeast(0)) { out.append('\n') }
        }

        fun walk(node: Node) {
            if (node is TextNode) {
                val text = node.text().let { if (out.isEmpty() || out.last() == '\n' || out.last() == ' ') it.trimStart() else it }
                out.append(text)
                return
            }
            val element = node as? Element ?: return
            val tag = element.normalName()
            val separator = when (tag) {
                "p" -> FROM_HTML_SEPARATOR_LINE_BREAK_PARAGRAPH
                in headings -> FROM_HTML_SEPARATOR_LINE_BREAK_HEADING
                "li" -> FROM_HTML_SEPARATOR_LINE_BREAK_LIST_ITEM
                "ul", "ol" -> FROM_HTML_SEPARATOR_LINE_BREAK_LIST
                "div" -> FROM_HTML_SEPARATOR_LINE_BREAK_DIV
                "blockquote" -> FROM_HTML_SEPARATOR_LINE_BREAK_BLOCKQUOTE
                else -> null
            }
            if (tag == "br") {
                out.append('\n')
                return
            }
            separator?.let(::breakBlock)
            val start = out.length
            element.childNodes().forEach(::walk)
            when (tag) {
                "b", "strong", in headings -> Typeface.BOLD
                "i", "em", "cite", "dfn" -> Typeface.ITALIC
                else -> null
            }?.let { spans += Triple(StyleSpan(it), start, out.length) }
            if (tag == "u" || tag == "ins") spans += Triple(UnderlineSpan(), start, out.length)
            if (tag == "a" && element.hasAttr("href")) spans += Triple(URLSpan(element.attr("href")), start, out.length)
            separator?.let(::breakBlock)
        }

        Jsoup.parseBodyFragment(source).body().childNodes().forEach(::walk)
        return SpannableString(out).also { text ->
            for ((what, start, end) in spans) if (start < end) text.setSpan(what, start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        }
    }
}
