package tsunagu.webview

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit
import java.util.zip.ZipFile

// The browser behind WebView: an installed Chromium-based browser, or a downloaded headless shell.
internal object Browser {
    lateinit var dir: File

    private val downloadDir get() = File(dir, "headless-shell")
    private val profileDir get() = File(dir, "profile")
    private val pidFile get() = File(dir, "browser.pid")

    private var process: Process? = null
    private var connection: CdpConnection? = null
    private var userAgent: String? = null
    private var users = 0
    private var idleStop: ScheduledFuture<*>? = null
    private val timer = Executors.newSingleThreadScheduledExecutor { r -> Thread(r, "webview-idle").apply { isDaemon = true } }

    init {
        Runtime.getRuntime().addShutdownHook(Thread { synchronized(this) { stop() } })
    }

    /** Starts the browser if needed; pair every call with [release]. */
    @Synchronized
    fun acquire(): CdpConnection {
        idleStop?.cancel(false)
        idleStop = null
        val live = connection?.takeIf { !it.closed && process?.isAlive == true } ?: start()
        users++
        return live
    }

    @Synchronized
    fun release() {
        users = (users - 1).coerceAtLeast(0)
        if (users == 0) idleStop = timer.schedule({ synchronized(this) { if (users == 0) stop() } }, IDLE_MINUTES, TimeUnit.MINUTES)
    }

    /** The browser's own User-Agent, without the Headless marker sites look for. */
    @Synchronized
    fun defaultUserAgent(): String? = userAgent

    /** Deletes the downloaded browser once no installed extension opens a WebView. */
    @Synchronized
    fun pruneUnless(needed: () -> Boolean) {
        if (!::dir.isInitialized) return
        if (!downloadDir.exists() || needed()) return
        if (process?.info()?.command()?.orElse("")?.startsWith(downloadDir.path) == true) stop()
        downloadDir.deleteRecursively()
        println("webview: removed the downloaded browser, no installed extension uses it")
    }

    private fun start(): CdpConnection {
        stop()
        killLeftover()
        val exe = installed() ?: downloaded() ?: download()
        profileDir.deleteRecursively()
        profileDir.mkdirs()
        val args = buildList {
            add(exe.path)
            if (!exe.name.startsWith("chrome-headless-shell")) add("--headless=new")
            if (System.getProperty("user.name") == "root") add("--no-sandbox")
            addAll(
                listOf(
                    "--remote-debugging-port=0", "--user-data-dir=${profileDir.path}",
                    "--no-first-run", "--no-default-browser-check", "--disable-gpu", "--mute-audio",
                    "--disable-extensions", "--disable-sync", "--disable-background-networking",
                    "--password-store=basic", "--use-mock-keychain", "about:blank",
                ),
            )
        }
        val proc = ProcessBuilder(args).redirectOutput(ProcessBuilder.Redirect.DISCARD)
            .redirectError(ProcessBuilder.Redirect.DISCARD).start()
        process = proc
        pidFile.writeText(proc.pid().toString())
        val port = File(profileDir, "DevToolsActivePort")
        val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(20)
        while (!port.exists() || port.readLines().size < 2) {
            if (!proc.isAlive) throw CdpException("browser ${exe.path} exited with ${proc.exitValue()}")
            if (System.nanoTime() > deadline) { stop(); throw CdpException("browser ${exe.path} did not start") }
            Thread.sleep(50)
        }
        val (p, path) = port.readLines()
        val conn = CdpConnection("ws://127.0.0.1:$p$path")
        conn.awaitOpen()
        connection = conn
        userAgent = conn.call("Browser.getVersion")["userAgent"]?.jsonPrimitive?.content?.replace("HeadlessChrome", "Chrome")
        println("webview: started ${exe.path}")
        return conn
    }

    private fun stop() {
        connection?.close()
        connection = null
        process?.let { p ->
            p.destroy()
            if (!p.waitFor(3, TimeUnit.SECONDS)) p.destroyForcibly()
        }
        process = null
        pidFile.delete()
        profileDir.deleteRecursively()
    }

    // A sandbox that was killed outright leaves its browser running.
    private fun killLeftover() {
        val pid = pidFile.takeIf { it.exists() }?.readText()?.trim()?.toLongOrNull() ?: return
        ProcessHandle.of(pid).filter { h -> h.info().arguments().orElse(emptyArray()).any { it.contains(profileDir.path) } }
            .ifPresent { it.destroyForcibly() }
        pidFile.delete()
    }

    private fun installed(): File? {
        System.getenv("TSUNAGU_BROWSER")?.let { File(it) }?.takeIf { it.canExecute() }?.let { return it }
        val os = System.getProperty("os.name").lowercase()
        val candidates = when {
            os.contains("win") -> listOfNotNull(System.getenv("ProgramFiles(x86)"), System.getenv("ProgramFiles"), System.getenv("LOCALAPPDATA"))
                .flatMap { root ->
                    listOf(
                        "Microsoft\\Edge\\Application\\msedge.exe", "Google\\Chrome\\Application\\chrome.exe",
                        "BraveSoftware\\Brave-Browser\\Application\\brave.exe", "Chromium\\Application\\chrome.exe",
                    ).map { File(root, it) }
                }
            os.contains("mac") -> listOf("Google Chrome", "Microsoft Edge", "Chromium", "Brave Browser")
                .map { File("/Applications/$it.app/Contents/MacOS/$it") }
            else -> listOf("google-chrome-stable", "google-chrome", "chromium", "chromium-browser", "microsoft-edge", "brave-browser", "brave")
                .flatMap { name -> System.getenv("PATH").orEmpty().split(File.pathSeparator).map { File(it, name) } }
        }
        return candidates.firstOrNull { it.isFile && it.canExecute() }
    }

    private fun downloaded(): File? = downloadDir.walkTopDown().maxDepth(3)
        .firstOrNull { it.isFile && it.name.startsWith("chrome-headless-shell") && it.extension in setOf("", "exe") && it.canExecute() }

    // Chrome for Testing's headless shell: the smallest Chromium Google ships.
    private fun download(): File {
        val platform = platform() ?: throw CdpException("no Chrome, Edge, Chromium or Brave installed, and none to download for this platform")
        println("webview: no browser installed, downloading Chrome's headless shell for $platform")
        val index = HTTP.newCall(Request.Builder().url(VERSIONS_URL).build()).execute().use { it.body.string() }
        val url = Json.parseToJsonElement(index).jsonObject["channels"]!!.jsonObject["Stable"]!!.jsonObject["downloads"]!!
            .jsonObject["chrome-headless-shell"]!!.jsonArray.map { it.jsonObject }
            .first { it["platform"]!!.jsonPrimitive.content == platform }["url"]!!.jsonPrimitive.content
        val zip = File.createTempFile("headless-shell", ".zip", dir.apply { mkdirs() })
        try {
            HTTP.newCall(Request.Builder().url(url).build()).execute().use { r ->
                if (!r.isSuccessful) throw CdpException("downloading the browser failed: HTTP ${r.code}")
                zip.outputStream().use { r.body.byteStream().copyTo(it) }
            }
            val staging = File(dir, "headless-shell.part").apply { deleteRecursively() }
            ZipFile(zip).use { z ->
                z.entries().asSequence().filter { !it.isDirectory }.forEach { e ->
                    val out = File(staging, e.name).canonicalFile
                    require(out.path.startsWith(staging.canonicalPath)) { "bad entry ${e.name}" }
                    out.parentFile.mkdirs()
                    z.getInputStream(e).use { input -> out.outputStream().use { input.copyTo(it) } }
                    out.setExecutable(true)
                }
            }
            downloadDir.deleteRecursively()
            staging.renameTo(downloadDir)
        } finally {
            zip.delete()
        }
        return downloaded() ?: throw CdpException("the downloaded browser has no chrome-headless-shell")
    }

    private fun platform(): String? {
        val os = System.getProperty("os.name").lowercase()
        val arm = System.getProperty("os.arch").lowercase().let { it == "aarch64" || it == "arm64" }
        return when {
            os.contains("win") -> if (arm) null else "win64"
            os.contains("mac") -> if (arm) "mac-arm64" else "mac-x64"
            os.contains("linux") -> if (arm) null else "linux64"
            else -> null
        }
    }

    /** Whether this extension file uses android.webkit.WebView. */
    fun usesWebView(file: File): Boolean = runCatching {
        ZipFile(file).use { z ->
            z.entries().asSequence().filter { it.name.endsWith(".dex") || it.name.endsWith(".class") }
                .any { e -> z.getInputStream(e).use { contains(it.readBytes(), MARKER) } }
        }
    }.getOrDefault(false)

    private fun contains(haystack: ByteArray, needle: ByteArray): Boolean {
        outer@ for (i in 0..haystack.size - needle.size) {
            for (j in needle.indices) if (haystack[i + j] != needle[j]) continue@outer
            return true
        }
        return false
    }

    private val MARKER = "android/webkit/WebView;".toByteArray()
    private const val IDLE_MINUTES = 2L
    private const val VERSIONS_URL = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"
    private val HTTP = OkHttpClient.Builder().readTimeout(5, TimeUnit.MINUTES).build()
}
