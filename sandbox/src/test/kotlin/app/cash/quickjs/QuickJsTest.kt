package app.cash.quickjs

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull
import kotlin.test.assertTrue

class QuickJsTest {
    private fun eval(script: String): Any? = QuickJs.create().use { it.evaluate(script) }

    @Test
    fun `converts results the way QuickJs does`() {
        assertEquals(2, eval("1 + 1"))
        assertEquals(0.5, eval("1 / 2"))
        assertEquals("ab", eval("'a' + 'b'"))
        assertEquals(true, eval("1 < 2"))
        assertNull(eval("undefined"))
        assertNull(eval("({ a: 1 })"))
        val array = eval("[1, 'x', null, [false]]") as Array<*>
        assertEquals(listOf(1, "x", null), array.take(3))
        assertEquals(listOf(false), (array[3] as Array<*>).toList())
    }

    @Test
    fun `script errors become QuickJsException`() {
        val e = assertFailsWith<QuickJsException> { eval("throw new Error('boom')") }
        assertTrue("boom" in e.message!!)
    }

    @Test
    fun `scripts cannot reach the host`() {
        assertFailsWith<QuickJsException> { eval("Java.type('java.lang.System').exit(1)") }
    }
}
