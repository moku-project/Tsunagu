package android.text.style

import android.graphics.Typeface
import android.text.TextPaint

abstract class CharacterStyle {
    abstract fun updateDrawState(tp: TextPaint)
}

abstract class MetricAffectingSpan : CharacterStyle() {
    abstract fun updateMeasureState(textPaint: TextPaint)
}

open class StyleSpan(val style: Int) : MetricAffectingSpan() {
    override fun updateDrawState(tp: TextPaint) = apply(tp)

    override fun updateMeasureState(textPaint: TextPaint) = apply(textPaint)

    private fun apply(paint: TextPaint) {
        val current = paint.getTypeface() ?: Typeface.DEFAULT
        paint.setTypeface(Typeface.create(current, current.style or style))
    }
}

open class UnderlineSpan : CharacterStyle() {
    override fun updateDrawState(tp: TextPaint) {
        tp.isUnderlineText = true
    }
}

abstract class ClickableSpan : CharacterStyle() {
    override fun updateDrawState(tp: TextPaint) {
        tp.color = tp.linkColor
        tp.isUnderlineText = true
    }
}

open class URLSpan(private val url: String?) : ClickableSpan() {
    fun getURL(): String? = url
}
