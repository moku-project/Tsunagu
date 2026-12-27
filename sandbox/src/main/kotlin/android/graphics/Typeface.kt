package android.graphics

import java.awt.Font
import java.io.File

class Typeface private constructor(internal val font: Font) {
    val style: Int get() = font.style

    val isBold: Boolean get() = font.isBold

    val isItalic: Boolean get() = font.isItalic

    companion object {
        const val NORMAL = 0
        const val BOLD = 1
        const val ITALIC = 2
        const val BOLD_ITALIC = 3

        @JvmField val DEFAULT = Typeface(Font(Font.SANS_SERIF, NORMAL, 1))

        @JvmField val DEFAULT_BOLD = Typeface(Font(Font.SANS_SERIF, BOLD, 1))

        @JvmField val SANS_SERIF = DEFAULT

        @JvmField val SERIF = Typeface(Font(Font.SERIF, NORMAL, 1))

        @JvmField val MONOSPACE = Typeface(Font(Font.MONOSPACED, NORMAL, 1))

        @JvmStatic
        fun create(family: Typeface?, style: Int): Typeface = Typeface((family ?: DEFAULT).font.deriveFont(style and BOLD_ITALIC))

        @JvmStatic
        fun create(familyName: String?, style: Int): Typeface {
            val family = when (familyName) {
                null, "sans-serif" -> Font.SANS_SERIF
                "serif" -> Font.SERIF
                "monospace" -> Font.MONOSPACED
                else -> familyName
            }
            return Typeface(Font(family, style and BOLD_ITALIC, 1))
        }

        @JvmStatic
        fun defaultFromStyle(style: Int): Typeface = create(DEFAULT, style)

        @JvmStatic
        fun createFromFile(file: File): Typeface = Typeface(Font.createFont(Font.TRUETYPE_FONT, file))

        @JvmStatic
        fun createFromFile(path: String): Typeface = createFromFile(File(path))
    }
}
