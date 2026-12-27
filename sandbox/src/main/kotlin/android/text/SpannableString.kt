package android.text

class SpannableString private constructor(private val text: String) : Spannable, CharSequence by text {
    private class Span(val what: Any, val start: Int, val end: Int, val flags: Int)

    private val spans = mutableListOf<Span>()

    constructor(source: CharSequence) : this(source.toString()) {
        if (source is Spanned) copySpans(source, 0, source.length)
    }

    private fun copySpans(source: Spanned, start: Int, end: Int) {
        for (what in source.getSpans(start, end, Any::class.java)) {
            val from = maxOf(source.getSpanStart(what), start) - start
            val to = minOf(source.getSpanEnd(what), end) - start
            setSpan(what, from, to, source.getSpanFlags(what))
        }
    }

    override fun subSequence(startIndex: Int, endIndex: Int): CharSequence =
        SpannableString(text.substring(startIndex, endIndex)).also { it.copySpans(this, startIndex, endIndex) }

    override fun setSpan(what: Any, start: Int, end: Int, flags: Int) {
        if (start < 0 || end > length || start > end) throw IndexOutOfBoundsException("setSpan ($start ... $end) of length $length")
        removeSpan(what)
        spans += Span(what, start, end, flags)
    }

    override fun removeSpan(what: Any) {
        spans.removeAll { it.what === what }
    }

    @Suppress("UNCHECKED_CAST")
    override fun <T> getSpans(start: Int, end: Int, type: Class<T>): Array<T> {
        val found = spans.filter { type.isInstance(it.what) && it.start <= end && it.end >= start && (it.start == it.end || start == end || (it.start != end && it.end != start)) }
        return (java.lang.reflect.Array.newInstance(type, found.size) as Array<T>).also { out -> found.forEachIndexed { i, s -> out[i] = s.what as T } }
    }

    override fun getSpanStart(tag: Any): Int = spans.firstOrNull { it.what === tag }?.start ?: -1

    override fun getSpanEnd(tag: Any): Int = spans.firstOrNull { it.what === tag }?.end ?: -1

    override fun getSpanFlags(tag: Any): Int = spans.firstOrNull { it.what === tag }?.flags ?: 0

    override fun nextSpanTransition(start: Int, limit: Int, type: Class<*>?): Int =
        spans.filter { type == null || type.isInstance(it.what) }
            .flatMap { listOf(it.start, it.end) }
            .filter { it in (start + 1) until limit }
            .minOrNull() ?: limit

    override fun toString(): String = text
}
