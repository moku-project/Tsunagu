package tsunagu.grpc

import io.github.oshai.kotlinlogging.KotlinLogging
import java.util.concurrent.TimeUnit

private val logger = KotlinLogging.logger {}

/**
 * Gives memory back to the system once the sandbox goes quiet. The serial collector only shrinks the heap
 * in a full collection, and a busy stretch (a chapter's pages, a page of covers, an extension loading)
 * otherwise leaves the heap at its high-water mark until the process ends. One full collection after
 * [idleNanos] without calls lets it shrink to what is live (the JVM is started with heap free ratios that
 * make it).
 */
class IdleHeapTrimmer(
    private val watchdog: CallGuard.Watchdog,
    private val idleNanos: Long = TimeUnit.MINUTES.toNanos(1),
    private val nanoTime: () -> Long = System::nanoTime,
    private val collect: () -> Unit = System::gc,
) {
    private var trimmedAfter = 0L

    /** Collects once if calls have finished since the last trim and none has run for [idleNanos]. */
    fun check(): Boolean {
        val last = watchdog.lastFinishedAt
        if (last == 0L || last == trimmedAfter || watchdog.activeCount() > 0) return false
        if (nanoTime() - last < idleNanos) return false
        trimmedAfter = last
        val rt = Runtime.getRuntime()
        val before = rt.totalMemory()
        collect()
        val after = rt.totalMemory()
        if (before - after >= 16L shl 20) {
            logger.info { "idle: heap shrank from ${before shr 20} MB to ${after shr 20} MB" }
        }
        return true
    }

    fun start(periodSeconds: Long = 20): Thread = Thread({
        while (!Thread.currentThread().isInterrupted) {
            try {
                Thread.sleep(TimeUnit.SECONDS.toMillis(periodSeconds))
                check()
            } catch (_: InterruptedException) {
                return@Thread
            } catch (e: Throwable) {
                logger.warn(e) { "idle heap trim failed" }
            }
        }
    }, "idle-heap-trim").apply { isDaemon = true; start() }
}
