package android.text

import android.text.style.CharacterStyle
import android.text.style.MetricAffectingSpan
import java.awt.Color
import java.awt.font.LineBreakMeasurer
import java.awt.font.TextAttribute
import java.text.AttributedString
import kotlin.math.ceil
import kotlin.math.floor

class StaticLayout @Deprecated("Use StaticLayout.Builder") constructor(
    source: CharSequence,
    paint: TextPaint,
    width: Int,
    align: Alignment,
    spacingmult: Float,
    spacingadd: Float,
    includepad: Boolean,
) : Layout(source, paint, width, align, spacingmult, spacingadd) {
    @Deprecated("Use StaticLayout.Builder")
    constructor(
        source: CharSequence,
        bufstart: Int,
        bufend: Int,
        paint: TextPaint,
        outerwidth: Int,
        align: Alignment,
        spacingmult: Float,
        spacingadd: Float,
        includepad: Boolean,
    ) : this(source.subSequence(bufstart, bufend), paint, outerwidth, align, spacingmult, spacingadd, includepad)

    private val height: Int

    override val lines: List<Line>

    init {
        val laid = mutableListOf<Line>()
        val frc = paint.renderContext()
        val bounds = paint.font().getMaxCharBounds(frc)
        val emptyAscent = ceil(paint.font().getLineMetrics("", frc).ascent).toInt()
        val emptyDescent = ceil(paint.font().getLineMetrics("", frc).descent).toInt()
        val pieces = mutableListOf<Triple<java.awt.font.TextLayout?, Int, Int>>()
        var offset = 0
        for (paragraph in source.split('\n')) {
            val end = offset + paragraph.length
            if (paragraph.isEmpty()) {
                pieces += Triple(null, emptyAscent, emptyDescent)
            } else {
                val measurer = LineBreakMeasurer(styled(source, offset, end, paint).iterator, frc)
                while (measurer.position < paragraph.length) {
                    val glyphs = measurer.nextLayout(width.toFloat().coerceAtLeast(1f))
                    pieces += Triple(glyphs, ceil(glyphs.ascent).toInt(), ceil(glyphs.descent).toInt())
                }
            }
            offset = end + 1
        }
        // Android pads the first line to the font's top and the last to its bottom, and adds no spacing after the last.
        var top = 0
        pieces.forEachIndexed { i, (glyphs, lineAscent, lineDescent) ->
            val ascent = if (includepad && i == 0) maxOf(lineAscent, ceil(-bounds.minY).toInt()) else lineAscent
            val descent = if (includepad && i == pieces.lastIndex) maxOf(lineDescent, ceil(bounds.maxY).toInt()) else lineDescent
            val extra = if (i == pieces.lastIndex) 0 else floor((lineAscent + lineDescent) * (spacingmult - 1) + spacingadd + 0.5f).toInt()
            laid += Line(glyphs, top, top + ascent)
            top += ascent + descent + extra
        }
        lines = laid
        height = top
    }

    override fun getHeight(): Int = height

    class Builder private constructor(
        private val source: CharSequence,
        private val start: Int,
        private val end: Int,
        private val paint: TextPaint,
        private val width: Int,
    ) {
        private var alignment = Alignment.ALIGN_NORMAL
        private var spacingAdd = 0f
        private var spacingMult = 1f
        private var includePad = true

        fun setAlignment(alignment: Alignment) = apply { this.alignment = alignment }

        fun setLineSpacing(spacingAdd: Float, spacingMult: Float) = apply {
            this.spacingAdd = spacingAdd
            this.spacingMult = spacingMult
        }

        fun setIncludePad(includePad: Boolean) = apply { this.includePad = includePad }

        fun setText(source: CharSequence, start: Int, end: Int): Builder = Builder(source, start, end, paint, width).also {
            it.alignment = alignment
            it.spacingAdd = spacingAdd
            it.spacingMult = spacingMult
            it.includePad = includePad
        }

        @Suppress("DEPRECATION")
        fun build(): StaticLayout = StaticLayout(source.subSequence(start, end), paint, width, alignment, spacingMult, spacingAdd, includePad)

        companion object {
            @JvmStatic
            fun obtain(source: CharSequence, start: Int, end: Int, paint: TextPaint, width: Int): Builder = Builder(source, start, end, paint, width)
        }
    }

    private companion object {
        // Each run between span edges gets the paint its character styles make of the layout's own.
        fun styled(text: CharSequence, start: Int, end: Int, paint: TextPaint): AttributedString {
            val out = AttributedString(text.subSequence(start, end).toString())
            val spanned = text as? Spanned
            var at = start
            while (at < end) {
                val next = spanned?.nextSpanTransition(at, end, CharacterStyle::class.java) ?: end
                val run = TextPaint(paint)
                spanned?.getSpans(at, next, CharacterStyle::class.java)?.forEach { style ->
                    if (style is MetricAffectingSpan) style.updateMeasureState(run)
                    style.updateDrawState(run)
                }
                out.addAttribute(TextAttribute.FONT, run.font(), at - start, next - start)
                out.addAttribute(TextAttribute.FOREGROUND, Color(run.color, true), at - start, next - start)
                if (run.isUnderlineText) out.addAttribute(TextAttribute.UNDERLINE, TextAttribute.UNDERLINE_ON, at - start, next - start)
                at = next
            }
            return out
        }
    }
}
