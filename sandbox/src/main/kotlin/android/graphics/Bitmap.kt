package android.graphics

import java.awt.image.BufferedImage
import java.io.InputStream
import java.io.OutputStream
import javax.imageio.IIOImage
import javax.imageio.ImageIO
import javax.imageio.ImageWriteParam
import javax.imageio.stream.MemoryCacheImageInputStream
import javax.imageio.stream.MemoryCacheImageOutputStream

/** An ARGB_8888 bitmap on a BufferedImage, whose ints use Android's color layout. */
class Bitmap private constructor(internal val image: BufferedImage, val config: Config) {

    enum class Config { ALPHA_8, RGB_565, ARGB_4444, ARGB_8888, RGBA_F16, HARDWARE, RGBA_1010102 }

    enum class CompressFormat { JPEG, PNG, WEBP, WEBP_LOSSY, WEBP_LOSSLESS }

    val width: Int get() = image.width

    val height: Int get() = image.height

    var isRecycled: Boolean = false
        private set

    fun getPixel(x: Int, y: Int): Int = image.getRGB(x, y)

    fun setPixel(x: Int, y: Int, color: Int) = image.setRGB(x, y, color)

    fun getPixels(pixels: IntArray, offset: Int, stride: Int, x: Int, y: Int, width: Int, height: Int) {
        image.getRGB(x, y, width, height, pixels, offset, stride)
    }

    fun setPixels(pixels: IntArray, offset: Int, stride: Int, x: Int, y: Int, width: Int, height: Int) {
        image.setRGB(x, y, width, height, pixels, offset, stride)
    }

    fun eraseColor(color: Int) {
        val g = image.createGraphics()
        try {
            g.composite = java.awt.AlphaComposite.Src
            g.color = java.awt.Color(color, true)
            g.fillRect(0, 0, width, height)
        } finally {
            g.dispose()
        }
    }

    @Suppress("UNUSED_PARAMETER")
    fun copy(config: Config, isMutable: Boolean): Bitmap = Bitmap(argbCopy(image), config)

    fun compress(format: CompressFormat, quality: Int, stream: OutputStream): Boolean {
        val jpeg = format == CompressFormat.JPEG
        // The JDK has no WebP encoder; lossless PNG keeps every pixel and readers sniff the format.
        val writer = ImageIO.getImageWritersByFormatName(if (jpeg) "jpeg" else "png").next()
        return try {
            MemoryCacheImageOutputStream(stream).use { out ->
                writer.output = out
                val param = writer.defaultWriteParam
                if (jpeg) {
                    param.compressionMode = ImageWriteParam.MODE_EXPLICIT
                    param.compressionQuality = quality.coerceIn(0, 100) / 100f
                }
                writer.write(null, IIOImage(if (jpeg) opaque(image) else image, null, null), param)
            }
            true
        } finally {
            writer.dispose()
        }
    }

    fun recycle() {
        isRecycled = true
    }

    companion object {
        @JvmStatic
        fun createBitmap(width: Int, height: Int, config: Config): Bitmap {
            require(width > 0 && height > 0) { "width and height must be > 0" }
            return Bitmap(BufferedImage(width, height, BufferedImage.TYPE_INT_ARGB), config)
        }

        @JvmStatic
        fun createBitmap(source: Bitmap, x: Int, y: Int, width: Int, height: Int): Bitmap =
            Bitmap(argbCopy(source.image.getSubimage(x, y, width, height)), source.config)

        internal fun decode(stream: InputStream): Bitmap? = try {
            MemoryCacheImageInputStream(stream).use { input ->
                val reader = ImageIO.getImageReaders(input).asSequence().firstOrNull() ?: return null
                try {
                    reader.input = input
                    Bitmap(argbCopy(reader.read(0)), Config.ARGB_8888)
                } finally {
                    reader.dispose()
                }
            }
        } catch (_: Exception) {
            null
        }

        private fun argbCopy(source: BufferedImage): BufferedImage = redraw(source, BufferedImage.TYPE_INT_ARGB)

        // JPEG has no alpha: like Android, transparent pixels come out black.
        private fun opaque(source: BufferedImage): BufferedImage = redraw(source, BufferedImage.TYPE_INT_RGB)

        private fun redraw(source: BufferedImage, type: Int): BufferedImage {
            val out = BufferedImage(source.width, source.height, type)
            val g = out.createGraphics()
            try {
                g.drawImage(source, 0, 0, null)
            } finally {
                g.dispose()
            }
            return out
        }
    }
}
