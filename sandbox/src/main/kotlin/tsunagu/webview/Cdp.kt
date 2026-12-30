package tsunagu.webview

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import java.io.IOException
import java.util.concurrent.CompletableFuture
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

class CdpException(message: String) : IOException(message)

internal fun interface CdpListener {
    fun onEvent(method: String, params: JsonObject, sessionId: String?)
}

/** One DevTools websocket; tabs share it through flattened sessions. */
internal class CdpConnection(wsUrl: String) : WebSocketListener() {
    private val ids = AtomicInteger()
    private val pending = ConcurrentHashMap<Int, CompletableFuture<JsonObject>>()
    private val listeners = CopyOnWriteArrayList<CdpListener>()
    private val socket: WebSocket = CLIENT.newWebSocket(Request.Builder().url(wsUrl).build(), this)
    private val opened = CompletableFuture<Unit>()

    @Volatile var closed = false
        private set

    fun awaitOpen() {
        opened.get(10, TimeUnit.SECONDS)
    }

    fun addListener(l: CdpListener) = listeners.add(l)
    fun removeListener(l: CdpListener) = listeners.remove(l)

    fun send(method: String, params: JsonObject = EMPTY, sessionId: String? = null): CompletableFuture<JsonObject> {
        val id = ids.incrementAndGet()
        val result = CompletableFuture<JsonObject>()
        pending[id] = result
        val message = buildJsonObject {
            put("id", id)
            put("method", method)
            put("params", params)
            sessionId?.let { put("sessionId", it) }
        }
        if (closed || !socket.send(message.toString())) {
            pending.remove(id)
            result.completeExceptionally(CdpException("browser connection closed"))
        }
        return result
    }

    fun call(method: String, params: JsonObject = EMPTY, sessionId: String? = null): JsonObject =
        try {
            send(method, params, sessionId).get(30, TimeUnit.SECONDS)
        } catch (e: java.util.concurrent.ExecutionException) {
            throw e.cause ?: e
        }

    fun close() {
        closed = true
        socket.close(1000, null)
        failPending()
    }

    override fun onOpen(webSocket: WebSocket, response: Response) {
        opened.complete(Unit)
    }

    override fun onMessage(webSocket: WebSocket, text: String) {
        val message = runCatching { Json.parseToJsonElement(text).jsonObject }.getOrNull() ?: return
        val id = message["id"]?.jsonPrimitive?.intOrNull
        if (id != null) {
            val result = pending.remove(id) ?: return
            val error = message["error"]
            if (error != null) result.completeExceptionally(CdpException(error.toString()))
            else result.complete(message["result"]?.jsonObject ?: EMPTY)
            return
        }
        val method = message["method"]?.jsonPrimitive?.content ?: return
        val params = message["params"]?.jsonObject ?: EMPTY
        val session = message["sessionId"]?.jsonPrimitive?.content
        listeners.forEach { runCatching { it.onEvent(method, params, session) } }
    }

    override fun onClosed(webSocket: WebSocket, code: Int, reason: String) = lost(CdpException("browser closed: $reason"))

    override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) = lost(t)

    private fun lost(t: Throwable) {
        closed = true
        opened.completeExceptionally(t)
        failPending()
    }

    private fun failPending() {
        pending.values.forEach { it.completeExceptionally(CdpException("browser connection closed")) }
        pending.clear()
    }

    companion object {
        val EMPTY = JsonObject(emptyMap())
        private val CLIENT = OkHttpClient.Builder().readTimeout(0, TimeUnit.MILLISECONDS).build()
    }
}
