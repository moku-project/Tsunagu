package tsunagu.webview

import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.webkit.ConsoleMessage
import android.webkit.JavascriptInterface
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import eu.kanade.tachiyomi.network.NetworkHelper
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.add
import kotlinx.serialization.json.addJsonObject
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import kotlinx.serialization.json.putJsonObject
import okhttp3.Cookie
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import java.util.Base64
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors

/** A browser tab standing in for one [WebView]. */
internal class BrowserPage(private val view: WebView) : CdpListener {
    private val conn = Browser.acquire()
    private val targetId: String
    private val sessionId: String
    private val main = Handler(Looper.getMainLooper())
    private val io = Executors.newCachedThreadPool { r -> Thread(r, "webview-io").apply { isDaemon = true } }
    private val documents = ConcurrentHashMap<String, Pair<String, String>>()
    private val interfaces = ConcurrentHashMap<String, Any>()
    private val scripts = ConcurrentHashMap<String, String>()

    @Volatile private var navigation: Pair<String, Map<String, String>>? = null
    @Volatile var url: String? = null
        private set

    init {
        try {
            targetId = conn.call("Target.createTarget", buildJsonObject { put("url", "about:blank") })["targetId"]!!.jsonPrimitive.content
            sessionId = conn.call("Target.attachToTarget", buildJsonObject { put("targetId", targetId); put("flatten", true) })["sessionId"]!!.jsonPrimitive.content
            conn.addListener(this)
            call("Page.enable")
            call("Runtime.enable")
            call("Fetch.enable", buildJsonObject { putJsonArray("patterns") { addJsonObject { put("urlPattern", "*") } } })
        } catch (e: Throwable) {
            Browser.release()
            throw e
        }
    }

    fun navigate(target: String, headers: Map<String, String>, document: Pair<String, String>?) {
        applyUserAgent()
        pushCookies(target)
        val to = when {
            document == null -> target.also { navigation = it to headers }
            target.startsWith("http") -> target.also { documents[it] = document }
            else -> "data:${document.second};charset=utf-8;base64," + Base64.getEncoder().encodeToString(document.first.toByteArray())
        }
        conn.send("Page.navigate", buildJsonObject { put("url", to) }, sessionId)
    }

    fun evaluate(script: String, callback: ((String) -> Unit)?) {
        val params = buildJsonObject { put("expression", script); put("returnByValue", true) }
        conn.send("Runtime.evaluate", params, sessionId).whenComplete { result, _ ->
            val value = result?.takeIf { "exceptionDetails" !in it }?.get("result")?.jsonObject?.get("value") ?: JsonNull
            callback?.let { cb -> main.post { cb(value.toString()) } }
        }
    }

    fun addInterface(name: String, obj: Any) {
        interfaces[name] = obj
        val methods = obj.javaClass.methods.filter { it.isAnnotationPresent(JavascriptInterface::class.java) }.map { it.name }.distinct()
        val source = """
            (() => {
              const call = window['$BINDING$name'];
              const api = {};
              for (const m of ${Json.encodeToString(JsonArray.serializer(), JsonArray(methods.map(::JsonPrimitive)))}) {
                api[m] = (...a) => { call(JSON.stringify([m, a.map((v) => v == null ? null : String(v))])); };
              }
              Object.defineProperty(window, '$name', { value: api, configurable: true });
            })();
        """.trimIndent()
        call("Runtime.addBinding", buildJsonObject { put("name", "$BINDING$name") })
        val id = call("Page.addScriptToEvaluateOnNewDocument", buildJsonObject { put("source", source) })["identifier"]!!.jsonPrimitive.content
        scripts.put(name, id)?.let { old -> call("Page.removeScriptToEvaluateOnNewDocument", buildJsonObject { put("identifier", old) }) }
    }

    fun removeInterface(name: String) {
        interfaces.remove(name)
        scripts.remove(name)?.let { call("Page.removeScriptToEvaluateOnNewDocument", buildJsonObject { put("identifier", it) }) }
    }

    fun stop() {
        conn.send("Page.stopLoading", sessionId = sessionId)
    }

    fun close() {
        conn.removeListener(this)
        url?.let { pullCookies(it) }
        conn.send("Target.closeTarget", buildJsonObject { put("targetId", targetId) })
        io.shutdown()
        Browser.release()
    }

    override fun onEvent(method: String, params: JsonObject, sessionId: String?) {
        if (sessionId != this.sessionId) return
        when (method) {
            "Fetch.requestPaused" -> io.execute { paused(params) }
            "Page.frameNavigated" -> {
                val frame = params["frame"]!!.jsonObject
                if (frame["parentId"] != null) return
                val at = frame["url"]!!.jsonPrimitive.content
                url = at
                main.post { view.webViewClient.onPageStarted(view, at, null) }
            }
            "Page.loadEventFired" -> {
                val at = url ?: return
                io.execute { pullCookies(at) }
                main.post {
                    view.webChromeClient?.onProgressChanged(view, 100)
                    view.webViewClient.onPageFinished(view, at)
                }
            }
            "Runtime.bindingCalled" -> {
                val name = params["name"]!!.jsonPrimitive.content.removePrefix(BINDING)
                val payload = params["payload"]!!.jsonPrimitive.content
                io.execute { invoke(name, payload) }
            }
            "Runtime.consoleAPICalled" -> {
                val text = params["args"]?.jsonArray?.joinToString(" ") { arg ->
                    arg.jsonObject.let { it["value"]?.jsonPrimitive?.contentOrNull ?: it["description"]?.jsonPrimitive?.contentOrNull.orEmpty() }
                }.orEmpty()
                val level = when (params["type"]?.jsonPrimitive?.content) {
                    "error" -> ConsoleMessage.MessageLevel.ERROR
                    "warning" -> ConsoleMessage.MessageLevel.WARNING
                    "debug" -> ConsoleMessage.MessageLevel.DEBUG
                    else -> ConsoleMessage.MessageLevel.LOG
                }
                main.post { view.webChromeClient?.onConsoleMessage(ConsoleMessage(text, url, 0, level)) }
            }
        }
    }

    private fun paused(params: JsonObject) {
        val id = params["requestId"]!!.jsonPrimitive.content
        val request = params["request"]!!.jsonObject
        val target = request["url"]!!.jsonPrimitive.content
        val isMain = params["resourceType"]?.jsonPrimitive?.content == "Document" && params["frameId"]?.jsonPrimitive?.content == targetId
        try {
            if (isMain) documents.remove(target)?.let { (html, mime) -> return fulfill(id, 200, mapOf("Content-Type" to "$mime; charset=utf-8"), html.toByteArray()) }
            val headers = request["headers"]!!.jsonObject.mapValues { it.value.jsonPrimitive.content }.toMutableMap()
            val nav = navigation
            if (isMain && nav != null && nav.first == target) {
                headers.putAll(nav.second)
                navigation = null
            } else if (isMain && view.webViewClient.shouldOverrideUrlLoading(view, resourceRequest(target, request, headers, true))) {
                return fail(id)
            }
            val response = view.webViewClient.shouldInterceptRequest(view, resourceRequest(target, request, headers, isMain))
            if (response != null) return fulfill(id, response)
            conn.send("Fetch.continueRequest", buildJsonObject {
                put("requestId", id)
                if (isMain && headers.isNotEmpty()) putJsonArray("headers") { headers.forEach { (k, v) -> addJsonObject { put("name", k); put("value", v) } } }
            }, sessionId)
        } catch (e: Throwable) {
            println("webview: request $target failed: ${e.message}")
            fail(id)
        }
    }

    private fun resourceRequest(target: String, request: JsonObject, headers: Map<String, String>, isMain: Boolean) = object : WebResourceRequest {
        override fun getUrl(): Uri = Uri.parse(target)
        override fun isForMainFrame() = isMain
        override fun isRedirect() = false
        override fun hasGesture() = false
        override fun getMethod() = request["method"]?.jsonPrimitive?.content ?: "GET"
        override fun getRequestHeaders() = headers.toMutableMap()
    }

    private fun fulfill(id: String, response: WebResourceResponse) {
        val headers = response.responseHeaders.toMutableMap()
        if (headers.keys.none { it.equals("Content-Type", true) } && response.mimeType != null) {
            headers["Content-Type"] = response.mimeType + (response.encoding?.let { "; charset=$it" } ?: "")
        }
        fulfill(id, response.statusCode, headers, response.data?.use { it.readBytes() } ?: ByteArray(0))
    }

    private fun fulfill(id: String, status: Int, headers: Map<String, String>, body: ByteArray) {
        conn.send("Fetch.fulfillRequest", buildJsonObject {
            put("requestId", id)
            put("responseCode", status)
            putJsonArray("responseHeaders") { headers.forEach { (k, v) -> addJsonObject { put("name", k); put("value", v) } } }
            put("body", Base64.getEncoder().encodeToString(body))
        }, sessionId)
    }

    private fun fail(id: String) {
        conn.send("Fetch.failRequest", buildJsonObject { put("requestId", id); put("errorReason", "Aborted") }, sessionId)
    }

    private fun invoke(name: String, payload: String) {
        val obj = interfaces[name] ?: return
        val call = runCatching { Json.parseToJsonElement(payload).jsonArray }.getOrNull() ?: return
        val method = call[0].jsonPrimitive.content
        val args = call.getOrNull(1)?.jsonArray?.map { (it as? JsonPrimitive)?.contentOrNull } ?: emptyList()
        val target = obj.javaClass.methods.firstOrNull {
            it.name == method && it.parameterCount == args.size && it.isAnnotationPresent(JavascriptInterface::class.java)
        } ?: return
        runCatching { target.invoke(obj, *args.toTypedArray()) }.onFailure { println("webview: $name.$method threw ${it.cause ?: it}") }
    }

    private fun applyUserAgent() {
        val agent = view.settings.userAgentString?.takeIf { it.isNotBlank() } ?: Browser.defaultUserAgent() ?: return
        call("Emulation.setUserAgentOverride", buildJsonObject { put("userAgent", agent) })
    }

    private fun pushCookies(target: String) {
        val httpUrl = target.toHttpUrlOrNull() ?: return
        val cookies = store().get(httpUrl)
        if (cookies.isEmpty()) return
        call("Network.setCookies", buildJsonObject {
            putJsonArray("cookies") {
                cookies.forEach { c ->
                    addJsonObject {
                        put("name", c.name); put("value", c.value); put("domain", c.domain); put("path", c.path)
                        put("secure", c.secure); put("httpOnly", c.httpOnly)
                        if (c.persistent) put("expires", c.expiresAt / 1000.0)
                    }
                }
            }
        })
    }

    private fun pullCookies(at: String) {
        val httpUrl = at.toHttpUrlOrNull() ?: return
        val result = runCatching {
            conn.call("Network.getCookies", buildJsonObject { putJsonArray("urls") { add(at) } }, sessionId)
        }.getOrNull() ?: return
        val cookies = result["cookies"]?.jsonArray?.mapNotNull { it.jsonObject.toCookie() }.orEmpty()
        store().addAll(httpUrl, cookies)
    }

    private fun JsonObject.toCookie(): Cookie? = runCatching {
        Cookie.Builder().apply {
            name(this@toCookie["name"]!!.jsonPrimitive.content)
            value(this@toCookie["value"]!!.jsonPrimitive.content)
            val domain = this@toCookie["domain"]!!.jsonPrimitive.content
            if (domain.startsWith(".")) domain(domain.removePrefix(".")) else hostOnlyDomain(domain)
            path(this@toCookie["path"]?.jsonPrimitive?.content ?: "/")
            if (this@toCookie["secure"]?.jsonPrimitive?.boolean == true) secure()
            if (this@toCookie["httpOnly"]?.jsonPrimitive?.boolean == true) httpOnly()
            val expires = (this@toCookie["expires"] as? JsonPrimitive)?.contentOrNull?.toDoubleOrNull() ?: -1.0
            if (this@toCookie["session"]?.jsonPrimitive?.boolean != true && expires > 0) expiresAt((expires * 1000).toLong())
        }.build()
    }.getOrNull()

    private fun call(method: String, params: JsonObject = CdpConnection.EMPTY) = conn.call(method, params, sessionId)

    private fun store() = org.koin.core.context.GlobalContext.get().get<NetworkHelper>().cookieStore

    private companion object {
        const val BINDING = "__tsunagu_"
    }
}
