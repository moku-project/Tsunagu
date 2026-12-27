package android.webkit

object URLUtil {
    private val validPrefixes = listOf("http://", "https://", "file://", "content:", "about:", "javascript:")

    @JvmStatic
    fun isValidUrl(url: String?): Boolean =
        !url.isNullOrEmpty() && validPrefixes.any { url.startsWith(it, ignoreCase = true) }
}
