// Adapted from Aniyomi (https://github.com/aniyomiorg/aniyomi), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package eu.kanade.tachiyomi.util

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.okio.decodeFromBufferedSource
import kotlinx.serialization.serializer
import okhttp3.Response
import uy.kohesive.injekt.Injekt
import uy.kohesive.injekt.api.get

@Deprecated("Source developers should define their own extension functions for more flexibility")
inline fun <reified T> Response.parseAs(transform: (String) -> String): T =
    Injekt.get<Json>().decodeFromString(transform(body.string()))

@Deprecated("Source developers should define their own extension functions for more flexibility")
@ExperimentalSerializationApi
inline fun <reified T> Response.parseAs(): T = body.source().use {
    Injekt.get<Json>().decodeFromBufferedSource(serializer(), it)
}

@Deprecated("Source developers should define their own extension functions for more flexibility")
inline fun <reified T> String.parseAs(transform: (String) -> String): T = Injekt.get<Json>().decodeFromString(transform(this))

@Deprecated("Source developers should define their own extension functions for more flexibility")
inline fun <reified T> String.parseAs(): T = Injekt.get<Json>().decodeFromString(this)
