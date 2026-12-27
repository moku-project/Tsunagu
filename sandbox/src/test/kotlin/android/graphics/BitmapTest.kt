package android.graphics

import java.io.ByteArrayOutputStream
import java.util.Base64
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class BitmapTest {
    private val red = 0xFFFF0000.toInt()
    private val blue = 0xFF0000FF.toInt()

    // Two tiles swapped back, the way descrambling sources rebuild a page.
    @Test
    fun `canvas copies tiles between bitmaps`() {
        val scrambled = Bitmap.createBitmap(4, 2, Bitmap.Config.ARGB_8888)
        scrambled.setPixels(IntArray(4) { blue }, 0, 2, 0, 0, 2, 2)
        scrambled.setPixels(IntArray(4) { red }, 0, 2, 2, 0, 2, 2)

        val page = Bitmap.createBitmap(4, 2, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(page)
        canvas.drawBitmap(scrambled, Rect(2, 0, 4, 2), Rect(0, 0, 2, 2), null)
        canvas.drawBitmap(scrambled, Rect(0, 0, 2, 2), Rect(2, 0, 4, 2), null)

        assertEquals(red, page.getPixel(0, 0))
        assertEquals(blue, page.getPixel(3, 1))
    }

    @Test
    fun `compressed bitmaps decode back`() {
        val bitmap = Bitmap.createBitmap(3, 3, Bitmap.Config.ARGB_8888).apply { eraseColor(red) }
        for (format in listOf(Bitmap.CompressFormat.PNG, Bitmap.CompressFormat.JPEG, Bitmap.CompressFormat.WEBP)) {
            val bytes = ByteArrayOutputStream().also { bitmap.compress(format, 90, it) }.toByteArray()
            val decoded = assertNotNull(BitmapFactory.decodeByteArray(bytes, 0, bytes.size), format.name)
            assertEquals(3, decoded.width)
        }
    }

    @Test
    fun `decodes webp pages`() {
        val webp = Base64.getDecoder().decode("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
        assertEquals(1, assertNotNull(BitmapFactory.decodeByteArray(webp, 0, webp.size)).width)
    }

    @Test
    fun `undecodable bytes give null`() {
        assertNull(BitmapFactory.decodeByteArray(byteArrayOf(1, 2, 3), 0, 3))
    }
}
