package tsunagu.grpc

import io.github.oshai.kotlinlogging.KotlinLogging
import io.grpc.Context
import io.grpc.ForwardingServerCallListener
import io.grpc.Metadata
import io.grpc.ServerCall
import io.grpc.ServerCallHandler
import io.grpc.ServerInterceptor
import com.google.protobuf.Message
import java.lang.management.ManagementFactory
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executor
import java.util.concurrent.TimeUnit

private val logger = KotlinLogging.logger {}

/**
 * Stops extension work the server has given up on.
 *
 * Extension code runs on gRPC's worker threads and nothing used to stop it when the server's deadline passed or
 * the caller went away, so a source stuck in a loop (a regex backtracking over an unexpected page, a parser
 * spinning on a Cloudflare or error page) kept a core busy forever, and each new look at a title from it added
 * another. When a call is cancelled this interrupts its thread, which ends `runBlocking`, coroutine waits and
 * interruptible I/O. Pure CPU loops ignore interrupts, so [Watchdog] measures what abandoned calls keep burning,
 * names the extension in the log and, if [onRunaway] is set, gives up on the process.
 */
class CallGuard(private val watchdog: Watchdog) : ServerInterceptor {

    override fun <Req, Resp> interceptCall(
        call: ServerCall<Req, Resp>,
        headers: Metadata,
        next: ServerCallHandler<Req, Resp>,
    ): ServerCall.Listener<Req> {
        val method = call.methodDescriptor.bareMethodName ?: call.methodDescriptor.fullMethodName
        return object : ForwardingServerCallListener.SimpleForwardingServerCallListener<Req>(next.startCall(call, headers)) {
            @Volatile private var extensionId = ""

            override fun onMessage(message: Req) {
                extensionId = extensionIdOf(message)
                super.onMessage(message)
            }

            // Unary handlers run the whole method inside onHalfClose.
            override fun onHalfClose() = watchdog.guard(method, extensionId, Context.current()) { super.onHalfClose() }
        }
    }

    internal fun extensionIdOf(message: Any?): String {
        if (message !is Message) return ""
        val field = message.descriptorForType.findFieldByName("extension_id") ?: return ""
        return message.getField(field) as? String ?: ""
    }

    class Watchdog(
        /** How long an abandoned call may keep burning CPU before it counts as a runaway. */
        private val graceNanos: Long = TimeUnit.SECONDS.toNanos(30),
        /** How long a runaway may go on before [onRunaway] runs. */
        private val limitNanos: Long = TimeUnit.MINUTES.toNanos(2),
        private val onRunaway: ((Runaway) -> Unit)? = null,
        private val nanoTime: () -> Long = System::nanoTime,
    ) {
        data class Runaway(val method: String, val extensionId: String, val busyForNanos: Long, val stack: String)

        private class Active(val thread: Thread, val method: String, val extensionId: String) {
            @Volatile var running = true
            @Volatile var cancelledAt = 0L
            @Volatile var cpuAtCancel = -1L
            @Volatile var reported = false
        }

        private val threads = ManagementFactory.getThreadMXBean()
        private val active = ConcurrentHashMap.newKeySet<Active>()

        /** When the last call finished, by [nanoTime]; 0 before any has. */
        @Volatile var lastFinishedAt = 0L
            private set
        private val direct = Executor { it.run() }

        fun <T> guard(method: String, extensionId: String, ctx: Context, block: () -> T): T {
            val a = Active(Thread.currentThread(), method, extensionId)
            val listener = Context.CancellationListener {
                synchronized(a) {
                    if (!a.running) return@CancellationListener
                    a.cancelledAt = nanoTime()
                    a.cpuAtCancel = cpuNanos(a.thread)
                    a.thread.interrupt()
                }
            }
            active.add(a)
            ctx.addListener(listener, direct)
            try {
                return block()
            } finally {
                ctx.removeListener(listener)
                synchronized(a) { a.running = false }
                active.remove(a)
                lastFinishedAt = nanoTime()
                if (a.reported) {
                    logger.warn { "extension ${a.extensionId} finished ${a.method} long after it was abandoned" }
                }
                // Don't leave our interrupt on a pooled thread for the next call to trip over.
                Thread.interrupted()
            }
        }

        /** Checks abandoned calls once; [start] runs this every few seconds. */
        fun check() {
            val now = nanoTime()
            for (a in active) {
                if (!a.running || a.cancelledAt == 0L) continue
                val since = now - a.cancelledAt
                if (since < graceNanos) continue
                val cpu = cpuNanos(a.thread)
                // Mostly on-CPU since it was abandoned: still spinning, not waiting on the network.
                val burning = a.cpuAtCancel >= 0 && cpu >= 0 && cpu - a.cpuAtCancel >= since / 2
                if (!burning) continue
                val runaway = Runaway(a.method, a.extensionId, since, stackOf(a.thread))
                if (!a.reported) {
                    a.reported = true
                    logger.error {
                        "extension ${a.extensionId} is still using CPU in ${a.method} " +
                            "${TimeUnit.NANOSECONDS.toSeconds(since)}s after the server gave up on it; " +
                            "it is likely stuck in a loop on this source's pages\n${runaway.stack}"
                    }
                }
                if (since >= limitNanos) onRunaway?.invoke(runaway)
            }
        }

        fun start(periodSeconds: Long = 10): Thread = Thread({
            while (!Thread.currentThread().isInterrupted) {
                try {
                    Thread.sleep(TimeUnit.SECONDS.toMillis(periodSeconds))
                    check()
                } catch (_: InterruptedException) {
                    return@Thread
                } catch (e: Throwable) {
                    logger.warn(e) { "call watchdog check failed" }
                }
            }
        }, "call-watchdog").apply { isDaemon = true; start() }

        internal fun activeCount() = active.size

        private fun cpuNanos(t: Thread): Long =
            if (threads.isThreadCpuTimeSupported && threads.isThreadCpuTimeEnabled) threads.getThreadCpuTime(t.threadId()) else -1

        private fun stackOf(t: Thread): String =
            t.stackTrace.take(12).joinToString("\n") { "    at $it" }
    }
}
