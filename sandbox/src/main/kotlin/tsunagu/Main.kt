package tsunagu

import eu.kanade.tachiyomi.network.installConscrypt
import io.grpc.netty.shaded.io.grpc.netty.NettyServerBuilder
import io.grpc.protobuf.services.ProtoReflectionService
import java.io.File
import java.net.InetAddress
import java.net.InetSocketAddress
import java.util.concurrent.TimeUnit
import io.grpc.ServerInterceptors
import kotlin.system.exitProcess
import tsunagu.grpc.CallGuard
import tsunagu.grpc.ExtensionServiceImpl
import tsunagu.grpc.IdleHeapTrimmer

const val RUNAWAY_EXIT_CODE = 75

fun main() {
    // Sources draw on bitmaps; AWT must never reach for a display.
    System.setProperty("java.awt.headless", "true")
    installConscrypt()
    val port = System.getenv("SANDBOX_PORT")?.toIntOrNull() ?: 50051
    val registry = bootstrap(
        extensionsDir = File(System.getenv("SANDBOX_EXTENSIONS_DIR") ?: "extensions"),
        storageDir = File(System.getenv("SANDBOX_STORAGE_DIR") ?: "plugin-storage"),
        novelEnabled = System.getenv("SANDBOX_ENABLE_NOVEL")?.toBooleanStrictOrNull() ?: false,
    )
    // A CPU-looping extension can't be stopped inside the JVM, so exit.
    val watchdog = CallGuard.Watchdog(onRunaway = { r ->
        System.err.println("sandbox: exiting to stop extension ${r.extensionId}, stuck in ${r.method}")
        exitProcess(RUNAWAY_EXIT_CODE)
    }).also { it.start() }
    IdleHeapTrimmer(watchdog).start()
    val server = NettyServerBuilder
        // Loopback only: loading a jar runs its code.
        .forAddress(InetSocketAddress(InetAddress.getLoopbackAddress(), port))
        .addService(ServerInterceptors.intercept(ExtensionServiceImpl(registry), CallGuard(watchdog)))
        .addService(ProtoReflectionService.newInstance())
        .permitKeepAliveTime(15, TimeUnit.SECONDS)
        .permitKeepAliveWithoutCalls(true)
        .build()
        .start()
    println("tsunagu sandbox listening on ${InetAddress.getLoopbackAddress().hostAddress}:$port")
    server.awaitTermination()
}
