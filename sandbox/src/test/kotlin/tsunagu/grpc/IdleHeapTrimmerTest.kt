package tsunagu.grpc

import io.grpc.Context
import java.util.concurrent.TimeUnit
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class IdleHeapTrimmerTest {
    @Test
    fun collectsOnceAfterCallsGoQuiet() {
        var now = 0L
        val watchdog = CallGuard.Watchdog(nanoTime = { now })
        var collections = 0
        val trimmer = IdleHeapTrimmer(watchdog, idleNanos = TimeUnit.MINUTES.toNanos(1), nanoTime = { now }, collect = { collections++ })

        now = 1
        assertFalse(trimmer.check(), "nothing to give back before any call")

        watchdog.guard("GetImageBytes", "ext.a", Context.current()) {}
        now += TimeUnit.SECONDS.toNanos(30)
        assertFalse(trimmer.check(), "too soon after the last call")

        now += TimeUnit.SECONDS.toNanos(31)
        assertTrue(trimmer.check())
        now += TimeUnit.MINUTES.toNanos(5)
        assertFalse(trimmer.check(), "one collection per quiet stretch")

        watchdog.guard("GetImageBytes", "ext.a", Context.current()) {}
        now += TimeUnit.MINUTES.toNanos(2)
        assertTrue(trimmer.check(), "a new busy stretch earns another")
        assertEquals(2, collections)
    }
}
