package android.graphics

import java.awt.Font
import java.awt.font.FontRenderContext

open class Paint(flags: Int) {
    constructor() : this(0)

    constructor(paint: Paint) : this(paint.flags) {
        flags = paint.flags
        color = paint.color
        textSize = paint.textSize
        setTypeface(paint.getTypeface())
    }

    // Android adds bitmap filtering to every paint's flags.
    var flags: Int = flags or FILTER_BITMAP_FLAG

    var color: Int = 0xFF000000.toInt()

    var alpha: Int
        get() = color ushr 24
        set(value) {
            color = (color and 0xFFFFFF) or (value.coerceIn(0, 255) shl 24)
        }

    var isAntiAlias: Boolean
        get() = flags and ANTI_ALIAS_FLAG != 0
        set(value) = setFlag(ANTI_ALIAS_FLAG, value)

    var isFilterBitmap: Boolean
        get() = flags and FILTER_BITMAP_FLAG != 0
        set(value) = setFlag(FILTER_BITMAP_FLAG, value)

    var isUnderlineText: Boolean
        get() = flags and UNDERLINE_TEXT_FLAG != 0
        set(value) = setFlag(UNDERLINE_TEXT_FLAG, value)

    var textSize: Float = 12f

    private var face: Typeface? = null

    fun getTypeface(): Typeface? = face

    fun setTypeface(typeface: Typeface?): Typeface? {
        face = typeface
        return typeface
    }

    fun hasGlyph(string: String): Boolean = string.isNotEmpty() && font().canDisplayUpTo(string) == -1

    fun measureText(text: String): Float = font().getStringBounds(text, renderContext()).width.toFloat()

    internal fun font(): Font = (face ?: Typeface.DEFAULT).font.deriveFont(textSize)

    internal fun renderContext() = FontRenderContext(null, isAntiAlias, true)

    private fun setFlag(flag: Int, on: Boolean) {
        flags = if (on) flags or flag else flags and flag.inv()
    }

    companion object {
        const val ANTI_ALIAS_FLAG = 1
        const val FILTER_BITMAP_FLAG = 2
        const val DITHER_FLAG = 4
        const val UNDERLINE_TEXT_FLAG = 8
    }
}
