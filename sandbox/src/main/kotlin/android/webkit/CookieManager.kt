package android.webkit

import eu.kanade.tachiyomi.network.NetworkHelper
import okhttp3.Cookie
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import org.koin.core.context.GlobalContext

class CookieManager private constructor() {
    private val store get() = GlobalContext.get().get<NetworkHelper>().cookieStore

    fun setAcceptCookie(accept: Boolean) {}

    fun acceptCookie(): Boolean = true

    fun setAcceptThirdPartyCookies(view: WebView?, accept: Boolean) {}

    fun setCookie(url: String?, value: String?) {
        val httpUrl = url?.toHttpUrlOrNull() ?: return
        val cookie = value?.let { Cookie.parse(httpUrl, it) } ?: return
        store.addAll(httpUrl, listOf(cookie))
    }

    fun setCookie(url: String?, value: String?, callback: ValueCallback<Boolean>?) {
        setCookie(url, value)
        callback?.onReceiveValue(true)
    }

    fun getCookie(url: String?): String? {
        val httpUrl = url?.toHttpUrlOrNull() ?: return null
        return store.get(httpUrl).takeIf { it.isNotEmpty() }?.joinToString("; ") { "${it.name}=${it.value}" }
    }

    fun removeAllCookie() {
        store.removeAll()
    }

    fun removeAllCookies(callback: ValueCallback<Boolean>?) {
        store.removeAll()
        callback?.onReceiveValue(true)
    }

    fun removeSessionCookie() {}

    fun removeSessionCookies(callback: ValueCallback<Boolean>?) {
        callback?.onReceiveValue(true)
    }

    fun hasCookies(): Boolean = store.getStoredCookies().isNotEmpty()

    fun flush() {}

    companion object {
        private val instance = CookieManager()

        @JvmStatic
        fun getInstance(): CookieManager = instance
    }
}
