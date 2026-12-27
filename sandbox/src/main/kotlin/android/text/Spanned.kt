package android.text

interface Spanned : CharSequence {
    fun <T> getSpans(start: Int, end: Int, type: Class<T>): Array<T>

    fun getSpanStart(tag: Any): Int

    fun getSpanEnd(tag: Any): Int

    fun getSpanFlags(tag: Any): Int

    fun nextSpanTransition(start: Int, limit: Int, type: Class<*>?): Int

    companion object {
        const val SPAN_POINT_MARK_MASK = 0x33
        const val SPAN_MARK_MARK = 0x11
        const val SPAN_MARK_POINT = 0x12
        const val SPAN_POINT_MARK = 0x21
        const val SPAN_POINT_POINT = 0x22
        const val SPAN_PARAGRAPH = 0x33
        const val SPAN_INCLUSIVE_EXCLUSIVE = SPAN_MARK_MARK
        const val SPAN_INCLUSIVE_INCLUSIVE = SPAN_MARK_POINT
        const val SPAN_EXCLUSIVE_EXCLUSIVE = SPAN_POINT_MARK
        const val SPAN_EXCLUSIVE_INCLUSIVE = SPAN_POINT_POINT
    }
}

interface Spannable : Spanned {
    fun setSpan(what: Any, start: Int, end: Int, flags: Int)

    fun removeSpan(what: Any)
}

interface Editable : Spannable, Appendable
