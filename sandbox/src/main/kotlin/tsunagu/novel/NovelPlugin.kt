package tsunagu.novel

import org.graalvm.polyglot.Context
import org.graalvm.polyglot.Value
import java.util.concurrent.Callable
import java.util.concurrent.ExecutionException
import java.util.concurrent.ExecutorService
import java.util.concurrent.TimeUnit

data class NovelItem(val name: String, val path: String, val cover: String? = null)

data class ChapterItem(
    val name: String,
    val path: String,
    val chapterNumber: Double? = null,
    val releaseTime: String? = null,
    val page: String? = null,
)

data class SourceNovel(
    val name: String,
    val path: String,
    val cover: String? = null,
    val genres: String? = null,
    val summary: String? = null,
    val author: String? = null,
    val artist: String? = null,
    val status: String? = null,
    val chapters: List<ChapterItem> = emptyList(),
    val totalPages: Int? = null,
)

class NovelPluginException(message: String) : Exception(message)

class NovelPlugin(
    val id: String,
    val name: String,
    val site: String,
    val lang: String,
    val version: String,
    private val context: Context,
    private val pluginValue: Value,
    private val exec: ExecutorService,
    private val jsThread: Thread,
) : AutoCloseable {

    private fun <T> onJs(block: () -> T): T {
        if (Thread.currentThread() === jsThread) return block()
        val future = exec.submit(Callable { block() })
        return try {
            future.get()
        } catch (e: ExecutionException) {
            throw e.cause ?: e
        } catch (e: InterruptedException) {
            // Stop the script too, or a looping plugin blocks every later call.
            future.cancel(false)
            try {
                context.interrupt(java.time.Duration.ofSeconds(5))
            } catch (_: Throwable) {
                // Still in host code (a network wait); its own timeouts end that.
            }
            throw e
        }
    }

    private val callAsync: Value = context.eval(
        "js",
        """
        (function(fn, thisArg, args) {
            var box = { done: false, value: undefined, error: undefined };
            fn.apply(thisArg, args).then(
                function(v) { box.done = true; box.value = v; },
                function(e) {
                    box.done = true;
                    if (typeof e === "string") box.error = e;
                    else if (e && typeof e.message === "string") box.error = e.message;
                    else box.error = "non-string error thrown";
                }
            );
            return box;
        })
        """.trimIndent(),
    )

    private fun callMethod(methodName: String, vararg args: Any?): Value {
        val method = pluginValue.getMember(methodName)
            ?: throw NovelPluginException("$id: plugin has no method $methodName")
        val box = callAsync.execute(method, pluginValue, args.toList().toTypedArray())
        val bindings = context.getBindings("js")
        val runNextTimer = bindings.getMember("__runNextTimer")
        while (!box.getMember("done").asBoolean() && runNextTimer.execute().asBoolean()) {
            // Each pass fires the earliest timer; its microtasks drain when execute returns.
        }
        bindings.getMember("__clearTimers").execute()
        if (!box.getMember("done").asBoolean()) {
            throw NovelPluginException(
                "$id: $methodName did not resolve synchronously " +
                    "(plugin likely used a real timer/delay, which this bridge doesn't support yet)",
            )
        }
        val error = box.getMember("error")
        if (error != null && !error.isNull) {
            val message = try {
                if (error.isString) error.asString() else "non-string error thrown"
            } catch (_: Throwable) {
                "unreadable error"
            }
            throw NovelPluginException("$id: $methodName threw: $message")
        }
        return box.getMember("value")
    }

    fun popularNovels(pageNo: Int): List<NovelItem> = onJs {
        toValueList(callMethod("popularNovels", pageNo, defaultOptionsValue())).map(::toNovelItem)
    }

    // Plugins read filters.<key>.value, so a bare {} throws inside them.
    private fun defaultOptionsValue(): Value =
        defaultOptionsBuilder.execute(pluginValue)

    private val defaultOptionsBuilder: Value = context.eval(
        "js",
        "(function(p) { return { filters: p.filters || {}, showLatestNovels: false }; })",
    )

    fun searchNovels(searchTerm: String, pageNo: Int): List<NovelItem> = onJs {
        toValueList(callMethod("searchNovels", searchTerm, pageNo)).map(::toNovelItem)
    }

    fun parseNovel(novelPath: String): SourceNovel = onJs {
        toSourceNovel(callMethod("parseNovel", novelPath))
    }

    fun parseChapter(chapterPath: String): String = onJs {
        callMethod("parseChapter", chapterPath).asString()
    }

    // LNReader's rule: the plugin's resolveUrl, else the site joined with the path.
    fun novelUrl(path: String): String = onJs {
        if (pluginValue.hasMember("resolveUrl")) {
            pluginValue.invokeMember("resolveUrl", path, true).asString()
        } else if (path.startsWith("http")) {
            path
        } else {
            site.trimEnd('/') + "/" + path.trimStart('/')
        }
    }

    override fun close() {
        try {
            exec.submit { context.close(true) }.get(5, TimeUnit.SECONDS)
        } catch (_: Throwable) {
        }
        exec.shutdownNow()
    }

    private fun toValueList(v: Value): List<Value> = (0 until v.arraySize).map { v.getArrayElement(it) }

    private fun toNovelItem(v: Value) = NovelItem(
        name = v.str("name") ?: "",
        path = v.str("path") ?: "",
        cover = v.str("cover"),
    )

    private fun toChapterItem(v: Value) = ChapterItem(
        name = v.str("name") ?: "",
        path = v.str("path") ?: "",
        chapterNumber = v.dbl("chapterNumber"),
        releaseTime = v.str("releaseTime"),
        page = v.str("page"),
    )

    private fun toSourceNovel(v: Value) = SourceNovel(
        name = v.str("name") ?: "",
        path = v.str("path") ?: "",
        cover = v.str("cover"),
        genres = v.str("genres"),
        summary = v.str("summary"),
        author = v.str("author"),
        artist = v.str("artist"),
        status = v.str("status"),
        chapters = v.getMember("chapters")?.let { toValueList(it).map(::toChapterItem) } ?: emptyList(),
        totalPages = v.dbl("totalPages")?.toInt(),
    )
}
