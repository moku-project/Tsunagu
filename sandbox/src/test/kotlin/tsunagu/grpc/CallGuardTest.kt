package tsunagu.grpc

import io.grpc.Context
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import sandbox.v1.Sandbox
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
import java.util.concurrent.locks.LockSupport
import kotlin.concurrent.thread
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CallGuardTest {
    private val ms = TimeUnit.MILLISECONDS::toNanos

    @Test
    fun cancellingACallEndsItsCoroutineWait() {
        val watchdog = CallGuard.Watchdog()
        val ctx = Context.current().withCancellation()
        val started = CountDownLatch(1)
        val outcome = AtomicReference<Throwable?>()
        val flagAfter = AtomicBoolean(true)
        val t = thread {
            try {
                watchdog.guard("GetDetails", "ext.a", ctx) {
                    runBlocking { started.countDown(); delay(30_000) }
                }
            } catch (e: Throwable) {
                outcome.set(e)
            }
            flagAfter.set(Thread.currentThread().isInterrupted)
        }
        assertTrue(started.await(5, TimeUnit.SECONDS))
        ctx.cancel(null)
        t.join(5_000)
        assertFalse(t.isAlive, "the abandoned call should end promptly")
        assertTrue(outcome.get() is InterruptedException, "got ${outcome.get()}")
        assertFalse(flagAfter.get(), "the pooled thread must not stay interrupted")
        assertEquals(0, watchdog.activeCount())
    }

    @Test
    fun namesAnAbandonedCallThatKeepsSpinning() {
        val runaway = AtomicReference<CallGuard.Watchdog.Runaway?>()
        val watchdog = CallGuard.Watchdog(graceNanos = ms(200), limitNanos = ms(400), onRunaway = { runaway.set(it) })
        val ctx = Context.current().withCancellation()
        val stop = AtomicBoolean(false)
        val started = CountDownLatch(1)
        val t = thread {
            runCatching {
                watchdog.guard("GetDetails", "ext.spinning", ctx) {
                    started.countDown()
                    var x = 0L
                    while (!stop.get()) x += 1 // ignores interrupts, like a backtracking regex
                    x
                }
            }
        }
        try {
            assertTrue(started.await(5, TimeUnit.SECONDS))
            ctx.cancel(null)
            Thread.sleep(700)
            watchdog.check()
            val r = assertNotNull(runaway.get(), "a call spinning after cancel should be reported")
            assertEquals("ext.spinning", r.extensionId)
            assertEquals("GetDetails", r.method)
        } finally {
            stop.set(true)
            t.join(5_000)
        }
    }

    @Test
    fun leavesAnAbandonedCallThatIsOnlyWaiting() {
        val runaway = AtomicReference<CallGuard.Watchdog.Runaway?>()
        val watchdog = CallGuard.Watchdog(graceNanos = ms(200), limitNanos = ms(400), onRunaway = { runaway.set(it) })
        val ctx = Context.current().withCancellation()
        val stop = AtomicBoolean(false)
        val started = CountDownLatch(1)
        val t = thread {
            runCatching {
                watchdog.guard("GetDetails", "ext.slow", ctx) {
                    started.countDown()
                    // A blocking socket read that ignores interrupts: idle, not burning CPU. (parkNanos returns at
                    // once while the interrupt flag is set, so clear it to stay idle.)
                    while (!stop.get()) { Thread.interrupted(); LockSupport.parkNanos(ms(20)) }
                }
            }
        }
        try {
            assertTrue(started.await(5, TimeUnit.SECONDS))
            ctx.cancel(null)
            Thread.sleep(700)
            watchdog.check()
            assertNull(runaway.get())
        } finally {
            stop.set(true)
            t.join(5_000)
        }
    }

    @Test
    fun aClientDeadlineStopsTheHandlerOverRealGrpc() {
        val handlerOutcome = AtomicReference<Throwable?>()
        val handlerDone = CountDownLatch(1)
        val service = object : sandbox.v1.ExtensionServiceGrpc.ExtensionServiceImplBase() {
            override fun getDetails(
                request: Sandbox.EntryRequest,
                responseObserver: io.grpc.stub.StreamObserver<Sandbox.EntryDetails>,
            ) {
                try {
                    runBlocking { delay(30_000) }
                } catch (e: Throwable) {
                    handlerOutcome.set(e)
                } finally {
                    handlerDone.countDown()
                }
            }
        }
        val watchdog = CallGuard.Watchdog()
        val server = io.grpc.netty.shaded.io.grpc.netty.NettyServerBuilder
            .forAddress(java.net.InetSocketAddress(java.net.InetAddress.getLoopbackAddress(), 0))
            .addService(io.grpc.ServerInterceptors.intercept(service, CallGuard(watchdog)))
            .build().start()
        val channel = io.grpc.netty.shaded.io.grpc.netty.NettyChannelBuilder
            .forAddress(java.net.InetAddress.getLoopbackAddress().hostAddress, server.port).usePlaintext().build()
        try {
            val stub = sandbox.v1.ExtensionServiceGrpc.newBlockingStub(channel).withDeadlineAfter(300, TimeUnit.MILLISECONDS)
            val err = runCatching { stub.getDetails(Sandbox.EntryRequest.newBuilder().setExtensionId("ext.x").build()) }
            assertTrue(err.isFailure)
            assertTrue(handlerDone.await(5, TimeUnit.SECONDS), "the handler should stop soon after the deadline")
            assertTrue(handlerOutcome.get() is InterruptedException, "got ${handlerOutcome.get()}")
            assertEquals(0, watchdog.activeCount())
        } finally {
            channel.shutdownNow()
            server.shutdownNow()
        }
    }

    @Test
    fun readsTheExtensionIdFromRequests() {
        val guard = CallGuard(CallGuard.Watchdog())
        val req = Sandbox.EntryRequest.newBuilder().setExtensionId("eu.kanade.comix").setSourceEntryId("/t/1").build()
        assertEquals("eu.kanade.comix", guard.extensionIdOf(req))
        assertEquals("", guard.extensionIdOf(Sandbox.Empty.getDefaultInstance()))
    }
}
