package android.text

class SpannableString(source: CharSequence) : Spannable, CharSequence by source.toString() {
    private class Span(val what: Any, val start: Int, val end: Int, val flags: Int)

    private val text = source.toString()
    private val spans = mutableListOf<Span>()

    init {
        if (source is Spanned) {
            for (what in source.getSpans(0, source.length, Any::class.java)) {
                setSpan(what, source.getSpanStart(what), source.getSpanEnd(what), source.getSpanFlags(what))
            }
        }
    }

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
