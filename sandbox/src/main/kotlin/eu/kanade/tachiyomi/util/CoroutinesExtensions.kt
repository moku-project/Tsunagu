// Adapted from Aniyomi (https://github.com/aniyomiorg/aniyomi), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package eu.kanade.tachiyomi.util

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext

@Deprecated("Source developers should define their own extension functions for more flexibility")
suspend inline fun <A, B> Iterable<A>.parallelMap(crossinline f: suspend (A) -> B): List<B> =
    withContext(Dispatchers.IO) { map { async { f(it) } }.awaitAll() }

@Suppress("DEPRECATION")
@Deprecated("Source developers should define their own extension functions for more flexibility")
inline fun <A, B> Iterable<A>.parallelMapBlocking(crossinline f: suspend (A) -> B): List<B> =
    runBlocking { parallelMap(f) }

@Deprecated("Source developers should define their own extension functions for more flexibility")
suspend inline fun <A, B> Iterable<A>.parallelMapNotNull(crossinline f: suspend (A) -> B?): List<B> =
    withContext(Dispatchers.IO) { map { async { f(it) } }.awaitAll().filterNotNull() }

@Suppress("DEPRECATION")
@Deprecated("Source developers should define their own extension functions for more flexibility")
inline fun <A, B> Iterable<A>.parallelMapNotNullBlocking(crossinline f: suspend (A) -> B?): List<B> =
    runBlocking { parallelMapNotNull(f) }

@Deprecated("Source developers should define their own extension functions for more flexibility")
suspend inline fun <A, B> Iterable<A>.parallelFlatMap(crossinline f: suspend (A) -> Iterable<B>): List<B> =
    withContext(Dispatchers.IO) { map { async { f(it) } }.awaitAll().flatten() }

@Suppress("DEPRECATION")
@Deprecated("Source developers should define their own extension functions for more flexibility")
inline fun <A, B> Iterable<A>.parallelFlatMapBlocking(crossinline f: suspend (A) -> Iterable<B>): List<B> =
    runBlocking { parallelFlatMap(f) }

@Deprecated("Source developers should define their own extension functions for more flexibility")
suspend inline fun <A, B> Iterable<A>.parallelCatchingFlatMap(crossinline f: suspend (A) -> Iterable<B>): List<B> =
    withContext(Dispatchers.IO) {
        map {
            async {
                try {
                    f(it)
                } catch (e: Throwable) {
                    e.printStackTrace()
                    emptyList()
                }
            }
        }.awaitAll().flatten()
    }

@Suppress("DEPRECATION")
@Deprecated("Source developers should define their own extension functions for more flexibility")
inline fun <A, B> Iterable<A>.parallelCatchingFlatMapBlocking(crossinline f: suspend (A) -> Iterable<B>): List<B> =
    runBlocking { parallelCatchingFlatMap(f) }
