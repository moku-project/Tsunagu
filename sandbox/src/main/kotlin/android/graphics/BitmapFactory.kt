package android.graphics

import java.io.ByteArrayInputStream
import java.io.InputStream

@Suppress("UNUSED_PARAMETER")
object BitmapFactory {

    class Options {
        @JvmField
        var inMutable: Boolean = false
    }

    @JvmStatic
    fun decodeStream(stream: InputStream?): Bitmap? = decodeStream(stream, null, null)

    @JvmStatic
    fun decodeStream(stream: InputStream?, outPadding: Rect?, opts: Options?): Bitmap? = stream?.let(Bitmap::decode)

    @JvmStatic
    fun decodeByteArray(data: ByteArray, offset: Int, length: Int): Bitmap? = decodeByteArray(data, offset, length, null)

    @JvmStatic
    fun decodeByteArray(data: ByteArray, offset: Int, length: Int, opts: Options?): Bitmap? =
        decodeStream(ByteArrayInputStream(data, offset, length), null, opts)
}
