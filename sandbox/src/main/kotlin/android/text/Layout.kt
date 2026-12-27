package android.text

import android.graphics.Canvas
import java.awt.font.TextLayout

abstract class Layout protected constructor(
    private val text: CharSequence,
    private val paint: TextPaint,
    private val width: Int,
    private val alignment: Alignment,
    private val spacingMult: Float,
    private val spacingAdd: Float,
) {
    enum class Alignment { ALIGN_NORMAL, ALIGN_OPPOSITE, ALIGN_CENTER }

    // A laid-out line: its glyphs (null when empty), its top and its baseline.
    internal class Line(val glyphs: TextLayout?, val top: Int, val baseline: Int)

    internal abstract val lines: List<Line>

    fun getText(): CharSequence = text

    fun getPaint(): TextPaint = paint

    fun getWidth(): Int = width

    fun getAlignment(): Alignment = alignment

    fun getSpacingMultiplier(): Float = spacingMult

    fun getSpacingAdd(): Float = spacingAdd

    abstract fun getHeight(): Int

    fun getLineCount(): Int = lines.size

    fun getLineTop(line: Int): Int = if (line == lines.size) getHeight() else lines[line].top

    fun getLineBottom(line: Int): Int = getLineTop(line + 1)

    fun getLineBaseline(line: Int): Int = lines[line].baseline

    fun getLineWidth(line: Int): Float = lines[line].glyphs?.advance ?: 0f

    fun draw(canvas: Canvas) {
        for (line in lines) {
            val glyphs = line.glyphs ?: continue
            val x = when (alignment) {
                Alignment.ALIGN_NORMAL -> 0f
                Alignment.ALIGN_OPPOSITE -> width - glyphs.advance
                Alignment.ALIGN_CENTER -> (width - glyphs.advance) / 2
            }
            canvas.drawGlyphs(glyphs, x, line.baseline.toFloat(), paint.isAntiAlias)
        }
    }
}
