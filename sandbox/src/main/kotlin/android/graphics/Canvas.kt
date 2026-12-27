package android.graphics

import java.awt.AlphaComposite
import java.awt.Color
import java.awt.RenderingHints
import java.awt.font.TextLayout
import java.awt.geom.AffineTransform

class Canvas(private val bitmap: Bitmap) {
    private val g = bitmap.image.createGraphics()
    private val saved = ArrayDeque<AffineTransform>()

    val width: Int get() = bitmap.width

    val height: Int get() = bitmap.height

    fun drawBitmap(bitmap: Bitmap, src: Rect?, dst: Rect, paint: Paint?) {
        val s = src ?: Rect(0, 0, bitmap.width, bitmap.height)
        withPaint(paint) {
            g.drawImage(bitmap.image, dst.left, dst.top, dst.right, dst.bottom, s.left, s.top, s.right, s.bottom, null)
        }
    }

    fun drawBitmap(bitmap: Bitmap, left: Float, top: Float, paint: Paint?) {
        withPaint(paint) {
            g.drawImage(bitmap.image, AffineTransform.getTranslateInstance(left.toDouble(), top.toDouble()), null)
        }
    }

    fun drawColor(color: Int) {
        val transform = g.transform
        g.transform = AffineTransform()
        g.composite = AlphaComposite.SrcOver
        g.color = Color(color, true)
        g.fillRect(0, 0, width, height)
        g.transform = transform
    }

    fun save(): Int {
        saved.addLast(g.transform)
        return saved.size
    }

    fun restore() {
        g.transform = saved.removeLastOrNull() ?: throw IllegalStateException("Underflow in restore")
    }

    fun translate(dx: Float, dy: Float) = g.translate(dx.toDouble(), dy.toDouble())

    fun scale(sx: Float, sy: Float) = g.scale(sx.toDouble(), sy.toDouble())

    internal fun drawGlyphs(glyphs: TextLayout, x: Float, baseline: Float, antiAlias: Boolean) {
        g.setRenderingHint(RenderingHints.KEY_TEXT_ANTIALIASING, if (antiAlias) RenderingHints.VALUE_TEXT_ANTIALIAS_ON else RenderingHints.VALUE_TEXT_ANTIALIAS_OFF)
        g.composite = AlphaComposite.SrcOver
        glyphs.draw(g, x, baseline)
    }

    private inline fun withPaint(paint: Paint?, draw: () -> Unit) {
        // Android filters scaled bitmaps only when the paint asks; a null paint draws nearest-neighbour.
        g.setRenderingHint(
            RenderingHints.KEY_INTERPOLATION,
            if (paint?.isFilterBitmap == true) RenderingHints.VALUE_INTERPOLATION_BILINEAR else RenderingHints.VALUE_INTERPOLATION_NEAREST_NEIGHBOR,
        )
        g.composite = AlphaComposite.getInstance(AlphaComposite.SRC_OVER, (paint?.alpha ?: 255) / 255f)
        draw()
    }
}
