package tsunagu

import eu.kanade.tachiyomi.network.NetworkHelper
import java.io.File
import java.net.URLConnection
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.json.Json
import kotlinx.serialization.protobuf.ProtoBuf
import org.koin.core.context.startKoin
import org.koin.dsl.module
import tsunagu.grpc.MemoStore
import tsunagu.loader.Dex2JarConverter
import tsunagu.novel.PluginStorage
import tsunagu.registry.ExtensionRegistry
import tsunagu.source.GetSource
import tsunagu.source.SourceHttpServers

internal fun bootstrap(extensionsDir: File, storageDir: File, novelEnabled: Boolean): ExtensionRegistry {
    // Cached JarFile handles keep extension jars locked on Windows after unload.
    URLConnection.setDefaultUseCaches("jar", false)
    // Android sets this to Dalvik's agent; sources send it as their User-Agent.
    System.setProperty("http.agent", "Dalvik/2.1.0 (Linux; U; Android 14; Pixel 8 Build/UQ1A.240205.004)")
    startKoin { modules(extensionModule(storageDir)) }
    PluginStorage.baseDir = storageDir
    MemoStore.baseDir = File(storageDir, "memo")
    android.app.Application.prefsRoot = File(storageDir, "shared-prefs")
    Dex2JarConverter.cacheDir = File(storageDir, "converted-extensions")
    tsunagu.webview.Browser.dir = File(storageDir, "webview")
    val registry = ExtensionRegistry(extensionsDir, novelEnabled)
    GetSource.bind(registry)
    SourceHttpServers.bind(registry)
    registry.loadAll()
    return registry
}

// Extensions resolve these through Koin; a missing binding fails them at load.
@OptIn(ExperimentalSerializationApi::class)
internal fun extensionModule(storageDir: File) = module {
    // explicitNulls = false lets absent nullable keys decode; some extensions rely on it.
    single { Json { ignoreUnknownKeys = true; explicitNulls = false } }
    // Typed explicitly: the companion's type is ProtoBuf.Default, which a ProtoBuf lookup misses.
    single<ProtoBuf> { ProtoBuf }
    single { NetworkHelper(File(storageDir, "cookies.json")) }
    single { android.app.Application() }
}
