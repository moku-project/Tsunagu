package android.webkit

import android.content.Context
import android.net.Uri
import android.view.View
import android.os.Handler
import android.os.Looper
import tsunagu.webview.BrowserPage
import java.io.InputStream
import java.util.concurrent.Executors

open class WebSettings {
    var javaScriptEnabled: Boolean = false
    var domStorageEnabled: Boolean = false
    var userAgentString: String? = null
    var databaseEnabled: Boolean = false
    var blockNetworkImage: Boolean = false
    var loadsImagesAutomatically: Boolean = true
    var useWideViewPort: Boolean = false
    var loadWithOverviewMode: Boolean = false
    var cacheMode: Int = 0
    var mediaPlaybackRequiresUserGesture: Boolean = true
    var mixedContentMode: Int = 0

    fun setSupportZoom(support: Boolean) {}
    fun setSupportMultipleWindows(support: Boolean) {}
    fun setJavaScriptCanOpenWindowsAutomatically(flag: Boolean) {}
    fun setAppCacheEnabled(flag: Boolean) {}

    companion object {
        const val LOAD_DEFAULT = -1
        const val LOAD_NO_CACHE = 2
        const val LOAD_CACHE_ELSE_NETWORK = 1
        const val LOAD_CACHE_ONLY = 3
        const val MIXED_CONTENT_ALWAYS_ALLOW = 0

        @JvmStatic
        fun getDefaultUserAgent(context: Context?): String =
            "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 " +
                "(KHTML, like Gecko) Chrome/130.0.0.0 Mobile Safari/537.36"
    }
}

interface WebResourceRequest {
    fun getUrl(): Uri
    fun isForMainFrame(): Boolean
    fun isRedirect(): Boolean
    fun hasGesture(): Boolean
    fun getMethod(): String
    fun getRequestHeaders(): MutableMap<String, String>
}

interface WebResourceError {
    fun getErrorCode(): Int
    fun getDescription(): CharSequence
}

class WebResourceResponse {
    var mimeType: String?
    var encoding: String?
    var statusCode: Int = 200
    var reasonPhrase: String? = null
    var responseHeaders: MutableMap<String, String> = mutableMapOf()
    var data: InputStream?

    constructor(mimeType: String?, encoding: String?, data: InputStream?) {
        this.mimeType = mimeType
        this.encoding = encoding
        this.data = data
    }

    constructor(
        mimeType: String?,
        encoding: String?,
        statusCode: Int,
        reasonPhrase: String,
        responseHeaders: MutableMap<String, String>?,
        data: InputStream?,
    ) {
        this.mimeType = mimeType
        this.encoding = encoding
        this.statusCode = statusCode
        this.reasonPhrase = reasonPhrase
        this.responseHeaders = responseHeaders ?: mutableMapOf()
        this.data = data
    }
}

open class WebViewClient {
    open fun shouldInterceptRequest(view: WebView?, request: WebResourceRequest?): WebResourceResponse? = null
    open fun shouldOverrideUrlLoading(view: WebView?, request: WebResourceRequest?): Boolean = false
    open fun onPageStarted(view: WebView?, url: String?, favicon: Any?) {}
    open fun onPageFinished(view: WebView?, url: String?) {}
    open fun onReceivedError(view: WebView?, request: WebResourceRequest?, error: WebResourceError?) {}
    open fun onReceivedHttpError(view: WebView?, request: WebResourceRequest?, errorResponse: WebResourceResponse?) {}
    open fun onRenderProcessGone(view: WebView?, detail: RenderProcessGoneDetail?): Boolean = false

    companion object {
        const val ERROR_HOST_LOOKUP = -2
        const val ERROR_CONNECT = -6
        const val ERROR_TIMEOUT = -8
    }
}

open class WebChromeClient {
    open fun onProgressChanged(view: WebView?, newProgress: Int) {}
    open fun onReceivedTitle(view: WebView?, title: String?) {}
    open fun onConsoleMessage(message: String?, lineNumber: Int, sourceID: String?) {}
    open fun onConsoleMessage(consoleMessage: ConsoleMessage): Boolean = false
    open fun getDefaultVideoPoster(): Any? = null
}

@Retention(AnnotationRetention.RUNTIME)
@Target(AnnotationTarget.FUNCTION)
annotation class JavascriptInterface

open class WebView(context: Context? = null) : View() {
    val settings: WebSettings = WebSettings()
    var webViewClient: WebViewClient = WebViewClient()
    var webChromeClient: WebChromeClient? = null

    private val ops = Executors.newSingleThreadExecutor { r -> Thread(r, "sandbox-webview").apply { isDaemon = true } }
    private val main = Handler(Looper.getMainLooper())
    @Volatile private var page: BrowserPage? = null
    @Volatile private var destroyed = false

    val url: String? get() = page?.url

    fun loadUrl(url: String) = loadUrl(url, mutableMapOf())
    fun loadUrl(url: String, additionalHttpHeaders: MutableMap<String, String>) =
        withPage(url) { it.navigate(url, additionalHttpHeaders, null) }
    fun loadData(data: String, mimeType: String?, encoding: String?) =
        loadDataWithBaseURL(null, data, mimeType, encoding, null)
    fun loadDataWithBaseURL(baseUrl: String?, data: String, mimeType: String?, encoding: String?, historyUrl: String?) {
        val target = baseUrl ?: "about:blank"
        withPage(target) { it.navigate(target, emptyMap(), data to (mimeType ?: "text/html")) }
    }

    fun evaluateJavascript(script: String, resultCallback: ValueCallback<String>?) {
        withPage(null, { resultCallback?.let { cb -> main.post { cb.onReceiveValue("null") } } }) {
            it.evaluate(script, resultCallback?.let { cb -> cb::onReceiveValue })
        }
    }

    fun addJavascriptInterface(obj: Any, name: String) = withPage(null) { it.addInterface(name, obj) }
    fun removeJavascriptInterface(name: String) = onPage { it.removeInterface(name) }
    fun stopLoading() = onPage { it.stop() }
    fun clearCache(includeDiskFiles: Boolean) {}
    fun clearFormData() {}
    fun clearHistory() {}
    fun onPause() {}
    fun onResume() {}

    fun destroy() {
        if (destroyed) return
        destroyed = true
        ops.execute { page?.close(); page = null }
        ops.shutdown()
    }

    private fun onPage(block: (BrowserPage) -> Unit) {
        if (!destroyed) ops.execute { page?.let { runCatching { block(it) } } }
    }

    private fun withPage(url: String?, onFail: () -> Unit = {}, block: (BrowserPage) -> Unit) {
        if (destroyed) return
        ops.execute {
            try {
                block(page ?: BrowserPage(this).also { page = it })
            } catch (e: Throwable) {
                println("webview: ${e.message}")
                onFail()
                if (url != null) main.post { webViewClient.onReceivedError(this, failedRequest(url), failure(e)) }
            }
        }
    }

    private fun failedRequest(url: String) = object : WebResourceRequest {
        override fun getUrl(): Uri = Uri.parse(url)
        override fun isForMainFrame() = true
        override fun isRedirect() = false
        override fun hasGesture() = false
        override fun getMethod() = "GET"
        override fun getRequestHeaders() = mutableMapOf<String, String>()
    }

    private fun failure(e: Throwable) = object : WebResourceError {
        override fun getErrorCode() = WebViewClient.ERROR_CONNECT
        override fun getDescription(): CharSequence = e.message ?: "WebView unavailable"
    }

    companion object {
        @JvmStatic
        fun setWebContentsDebuggingEnabled(enabled: Boolean) {}

        @JvmStatic
        fun getWebViewClassLoader(): ClassLoader? = WebView::class.java.classLoader
    }
}
