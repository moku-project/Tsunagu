package android.os

import java.util.Locale

class LocaleList(vararg locales: Locale) {
    private val list = locales.distinct()

    val isEmpty: Boolean get() = list.isEmpty()

    operator fun get(index: Int): Locale? = list.getOrNull(index)

    fun size(): Int = list.size

    fun toLanguageTags(): String = list.joinToString(",") { it.toLanguageTag() }

    override fun toString(): String = "[${list.joinToString(",")}]"

    companion object {
        @JvmStatic
        fun getDefault(): LocaleList = LocaleList(Locale.getDefault())

        @JvmStatic
        fun getEmptyLocaleList(): LocaleList = LocaleList()

        @JvmStatic
        fun forLanguageTags(list: String?): LocaleList =
            LocaleList(*list.orEmpty().split(',').filter { it.isNotBlank() }.map { Locale.forLanguageTag(it.trim()) }.toTypedArray())
    }
}
