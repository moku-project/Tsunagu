package tsunagu.novel

import org.graalvm.polyglot.Context
import org.graalvm.polyglot.Engine
import org.graalvm.polyglot.Source
import org.graalvm.polyglot.HostAccess
import org.graalvm.polyglot.PolyglotException
import org.graalvm.polyglot.Value
import tsunagu.loader.ContentType
import tsunagu.loader.ExtensionLoadException
import tsunagu.loader.LoadedExtension
import java.io.File
import java.util.concurrent.Callable
import java.util.concurrent.ExecutionException
import java.util.concurrent.Executors

object NovelPluginLoader {

    /**
     * One JavaScript engine for every novel plugin. Each plugin still gets a context of its own (its own
     * globals, run on its own thread), but contexts on a shared engine share the engine's runtime and the
     * parsed code they have in common, such as the glue below, instead of each plugin starting a whole
     * engine of its own.
     */
    private val engine: Engine by lazy { Engine.newBuilder("js", "regex").build() }

    // Built once, so every context evaluates the same source and the engine parses it once.
    private val glue: List<Source> by lazy {
        listOf(
            "promise-wrap.js" to PROMISE_WRAP_GLUE,
            "require.js" to NovelJsBridge.REQUIRE_GLUE,
            "form-data.js" to FORM_DATA_GLUE,
            "web.js" to NovelJsBridge.WEB_GLUE,
        ).map { (name, code) -> Source.newBuilder("js", code, name).buildLiteral() }
    }

    private const val PROMISE_WRAP_GLUE = """
        function __wrapPromise(v) { return Promise.resolve(v); }
    """

    private const val FORM_DATA_GLUE = """
        function FormData() {
            this._entries = [];
        }
        FormData.prototype.append = function(k, v) { this._entries.push([k, v]); };
    """

    fun load(file: File): LoadedExtension {
        val rawCode = file.readText()
        val storageNamespace = file.nameWithoutExtension

        val exec = Executors.newSingleThreadExecutor { r ->
            Thread(r, "novel-js-$storageNamespace").apply { isDaemon = true }
        }

        val plugin = try {
            exec.submit(Callable { buildPlugin(file, rawCode, storageNamespace, exec) }).get()
        } catch (e: ExecutionException) {
            exec.shutdownNow()
            throw e.cause ?: e
        } catch (e: Throwable) {
            exec.shutdownNow()
            throw e
        }

        return LoadedExtension(
            packageName = plugin.id,
            source = plugin,
            classLoader = NovelPluginLoader::class.java.classLoader,
            contentType = ContentType.NOVEL,
        )
    }

    private fun buildPlugin(
        file: File,
        rawCode: String,
        storageNamespace: String,
        exec: java.util.concurrent.ExecutorService,
    ): NovelPlugin {
        val context = Context.newBuilder("js", "regex")
            .engine(engine)
            .allowHostAccess(HostAccess.ALL)
            .allowHostClassLookup { false }
            .build()

        val (promiseWrap, require, formData, web) = glue
        context.eval(promiseWrap)
        val wrapPromise: Value = context.getBindings("js").getMember("__wrapPromise")

        context.getBindings("js").putMember("__hostRequire", NovelJsBridge.requireFn(storageNamespace, wrapPromise))
        context.eval(require)
        context.eval(formData)
        context.getBindings("js").putMember("__hostSleep", NovelJsBridge.hostSleep)
        context.eval(web)

        val wrapped = """
            (function() {
              var module = { exports: {} };
              var exports = module.exports;
              (function(require, module, exports) {
              $rawCode
              })(__require, module, exports);
              return module.exports.default;
            })()
        """.trimIndent()

        val pluginValue = try {
            context.eval("js", wrapped)
        } catch (e: PolyglotException) {
            context.close(true)
            throw ExtensionLoadException("failed to evaluate novel plugin ${file.name}: ${e.message}")
        }

        if (pluginValue == null || pluginValue.isNull) {
            context.close(true)
            throw ExtensionLoadException("novel plugin ${file.name} did not export a default plugin object")
        }

        val id = pluginValue.str("id") ?: run {
            context.close(true)
            throw ExtensionLoadException("novel plugin ${file.name} missing required field: id")
        }
        val name = pluginValue.str("name") ?: id
        val site = pluginValue.str("site") ?: ""
        val lang = pluginValue.str("lang") ?: ""
        val version = pluginValue.str("version") ?: "0.0.0"

        return NovelPlugin(id, name, site, lang, version, context, pluginValue, exec, Thread.currentThread())
    }
}
