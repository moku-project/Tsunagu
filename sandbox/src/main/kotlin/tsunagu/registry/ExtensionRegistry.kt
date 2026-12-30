package tsunagu.registry

import eu.kanade.tachiyomi.animesource.online.AnimeHttpSource
import okhttp3.OkHttpClient
import okhttp3.Request
import tsunagu.loader.ExtensionLoader
import tsunagu.loader.LoadedExtension
import tsunagu.source.SourceHttpServers
import tsunagu.webview.Browser
import java.io.Closeable
import java.io.File
import java.nio.file.FileSystemException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.util.concurrent.ConcurrentHashMap
import kotlin.concurrent.thread

class ExtensionDownloadException(message: String) : Exception(message)
class InvalidExtensionIdException(message: String) : Exception(message)

class ExtensionRegistry(
    private val extensionsDir: File,
    private val novelEnabled: Boolean = false,
) {
    private val extensions = ConcurrentHashMap<String, LoadedExtension>()
    private val pendingFiles = ConcurrentHashMap<String, File>()
    private val loadLocks = ConcurrentHashMap<String, Any>()
    private val client = OkHttpClient.Builder().addInterceptor(tsunagu.net.NativeHttp.interceptor).build()

    init {
        extensionsDir.mkdirs()
    }

    private fun requireSafeExtensionId(extensionId: String) {
        val safe = Regex("^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
        if (!safe.matches(extensionId)) {
            throw InvalidExtensionIdException("unsafe extension id: $extensionId")
        }
    }

    private fun targetFile(extensionId: String, ext: String): File {
        requireSafeExtensionId(extensionId)
        val target = File(extensionsDir, "$extensionId.$ext").canonicalFile
        if (!target.parentFile.canonicalFile.equals(extensionsDir.canonicalFile)) {
            throw InvalidExtensionIdException("resolved path escapes extensions dir: $extensionId")
        }
        return target
    }

    fun loadAll() {
        val packaged = extensionsDir.listFiles { file ->
            file.extension == "apk" || file.extension == "jar"
        }.orEmpty()
        tsunagu.loader.Dex2JarConverter.prune(packaged.filter { it.extension == "apk" })
        packaged.forEach { file ->
            runCatching { ExtensionLoader.peekPackageName(file) }
                .onSuccess { packageName -> pendingFiles[packageName] = file }
                .onFailure { println("FAILED to peek $file: ${it.stackTraceToString()}") }
        }
        if (novelEnabled) {
            extensionsDir.listFiles { file -> file.extension == "js" }?.forEach { file ->
                val named = renameSideload(file)
                pendingFiles[named.nameWithoutExtension] = named
            }
        }
        pruneBrowser()
    }

    // Rename legacy sideload-<nanos>.js files to <plugin id>.js.
    private fun renameSideload(file: File): File {
        if (!file.name.startsWith("sideload-")) return file
        return runCatching {
            val target = targetFile(ExtensionLoader.peekPackageName(file), "js")
            if (!target.exists()) Files.move(file.toPath(), target.toPath()) else file.delete()
            target
        }.getOrElse {
            println("FAILED to rename sideloaded plugin $file: ${it.message}")
            file
        }
    }

    private fun pruneBrowser() {
        thread(isDaemon = true, name = "webview-prune") {
            Browser.pruneUnless {
                extensionsDir.listFiles { f -> f.extension == "apk" || f.extension == "jar" }.orEmpty().any(Browser::usesWebView)
            }
        }
    }

    fun load(file: File): List<LoadedExtension> {
        val loaded = ExtensionLoader.load(file)
        loaded.forEach { extensions[it.id] = it }
        return loaded
    }

    // An id names one language; the file to load is the extension's, by package.
    fun get(extensionId: String): LoadedExtension? {
        extensions[extensionId]?.let { return it }
        val packageName = extensionId.substringBefore('#')
        val pendingFile = pendingFiles[packageName] ?: return null
        val lock = loadLocks.computeIfAbsent(packageName) { Any() }
        synchronized(lock) {
            extensions[extensionId]?.let { return it }
            if (!pendingFiles.containsKey(packageName)) return null
            val loaded = runCatching { load(pendingFile) }.getOrElse { e ->
                println("FAILED to lazily load extension $packageName: ${e.stackTraceToString()}")
                pendingFiles.remove(packageName)
                return null
            }
            pendingFiles.remove(packageName)
            if (loaded.first().packageName != packageName) {
                println("WARNING: extension file '${pendingFile.name}' declares id '${loaded.first().packageName}' (key mismatch, was cataloged as '$packageName')")
            }
            return extensions[extensionId]
        }
    }

    private fun languagesOf(packageName: String): List<LoadedExtension> =
        extensions.values.filter { it.packageName == packageName }.sortedBy { it.id != packageName }

    fun list(): List<LoadedExtension> = extensions.values.toList()

    fun install(sourceFile: File, extensionId: String): List<LoadedExtension> {
        val ext = sourceFile.extension.ifBlank { "apk" }
        if (ext == "js" && !novelEnabled) {
            throw InvalidExtensionIdException("novel extensions are disabled: $extensionId")
        }
        val target = targetFile(extensionId, ext)
        val upToDate = target.exists() && (target.canonicalFile == sourceFile.canonicalFile ||
            (target.length() == sourceFile.length() && Files.mismatch(target.toPath(), sourceFile.toPath()) == -1L))
        // Closing a loader mid-request breaks the call, so keep a current one.
        if (upToDate && get(extensionId) != null) return languagesOf(extensionId)
        evict(extensionId)
        if (!upToDate) {
            retryWhileLocked(target) { Files.copy(sourceFile.toPath(), target.toPath(), StandardCopyOption.REPLACE_EXISTING) }
        }
        return load(target)
    }

    fun holds(source: Any): Boolean = extensions.values.any { it.source === source }

    // Every language shares one class loader, so they go together.
    private fun evict(packageName: String) {
        val gone = languagesOf(packageName)
        gone.forEach { ext ->
            extensions.remove(ext.id)
            (ext.source as? AnimeHttpSource)?.let { runCatching { SourceHttpServers.stop(it.id) } }
            (ext.source as? AutoCloseable)?.let { runCatching { it.close() } }
        }
        gone.map { it.classLoader }.distinct().forEach { (it as? Closeable)?.let { l -> runCatching { l.close() } } }
        pendingFiles.remove(packageName)
    }

    // Windows keeps jars locked briefly after their classloader closes.
    private fun retryWhileLocked(target: File, write: () -> Unit) {
        var lastErr: Throwable? = null
        repeat(8) { attempt ->
            try {
                write()
                return
            } catch (e: FileSystemException) {
                lastErr = e
                System.gc()
                Thread.sleep(100L * (attempt + 1))
            }
        }
        throw lastErr ?: IllegalStateException("could not write $target")
    }

    fun installFromUrl(apkUrl: String?, jarUrl: String?, jsUrl: String?, extensionId: String): List<LoadedExtension> {
        if (jsUrl != null && !novelEnabled) {
            throw InvalidExtensionIdException("novel extensions are disabled: $extensionId")
        }
        val (url, ext) = when {
            jsUrl != null -> jsUrl to "js"
            jarUrl != null -> jarUrl to "jar"
            apkUrl != null -> apkUrl to "apk"
            else -> throw ExtensionDownloadException("no download url provided for $extensionId")
        }

        val request = Request.Builder().url(url).build()
        val response = client.newCall(request).execute()
        if (!response.isSuccessful) {
            response.close()
            throw ExtensionDownloadException("failed to download $url: HTTP ${response.code}")
        }
        val bytes = response.body.bytes()

        val target = targetFile(extensionId, ext)
        val upToDate = target.exists() && target.length() == bytes.size.toLong() && target.readBytes().contentEquals(bytes)
        if (upToDate && get(extensionId) != null) return languagesOf(extensionId)
        evict(extensionId)
        if (!upToDate) {
            retryWhileLocked(target) { Files.write(target.toPath(), bytes) }
        }
        return load(target)
    }

    fun uninstall(extensionId: String) {
        requireSafeExtensionId(extensionId)
        evict(extensionId)
        for (ext in listOf("apk", "jar", "js")) {
            val file = File(extensionsDir, "$extensionId.$ext")
            if (file.exists()) retryWhileLocked(file) { Files.delete(file.toPath()) }
        }
        pruneBrowser()
    }

    fun invalidateAll() {
        extensions.values.map { it.packageName }.distinct().forEach(::evict)
        loadAll()
    }
}
