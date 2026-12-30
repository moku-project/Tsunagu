package tsunagu.grpc

import eu.kanade.tachiyomi.animesource.model.FetchType
import eu.kanade.tachiyomi.animesource.model.SAnime
import eu.kanade.tachiyomi.animesource.model.SEpisode
import eu.kanade.tachiyomi.animesource.model.Video
import eu.kanade.tachiyomi.animesource.online.AnimeHttpSource
import eu.kanade.tachiyomi.source.model.SChapter
import eu.kanade.tachiyomi.source.model.SManga
import eu.kanade.tachiyomi.source.online.HttpSource
import eu.kanade.tachiyomi.network.GET
import eu.kanade.tachiyomi.network.awaitSuccess
import io.github.oshai.kotlinlogging.KotlinLogging
import io.grpc.Status
import io.grpc.StatusRuntimeException
import io.grpc.stub.StreamObserver
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import sandbox.v1.ExtensionServiceGrpc
import sandbox.v1.Sandbox
import tsunagu.loader.ContentType
import tsunagu.loader.ExtensionLoader
import tsunagu.loader.LoadedExtension
import tsunagu.novel.ChapterItem
import tsunagu.novel.NovelJsBridge
import tsunagu.novel.NovelPlugin
import tsunagu.source.NovelSources
import tsunagu.novel.SourceNovel
import tsunagu.grpc.AnimeFilterSerde
import tsunagu.grpc.FilterSerde.applyTo
import tsunagu.grpc.FilterSerde.toProto
import tsunagu.registry.ExtensionRegistry
import com.google.protobuf.UnsafeByteOperations
import java.io.File
import java.util.concurrent.Semaphore

private const val MAX_IMAGE_FETCHES = 8

private val RUNTIME_PACKAGES = listOf("java.", "javax.", "jdk.", "sun.", "kotlin.", "kotlinx.", "okhttp3.", "okio.", "io.grpc.", "com.google.", "android.", "org.jsoup.")

class ExtensionServiceImpl(
    private val registry: ExtensionRegistry,
) : ExtensionServiceGrpc.ExtensionServiceImplBase() {

    private val logger = KotlinLogging.logger {}

    private val verboseErrors = System.getenv("SANDBOX_VERBOSE_ERRORS")?.toBoolean() == true

    // Fair, so pages wait in arrival order.
    private val imageFetches = Semaphore(MAX_IMAGE_FETCHES, true)

    private fun compactCause(e: Throwable): String =
        generateSequence(e) { it.cause }
            .joinToString(" <- ") { "${it.javaClass.simpleName}: ${it.message?.take(200) ?: ""}".trim() }

    private fun appFrames(e: Throwable, limit: Int = 4): String {
        val root = generateSequence(e) { it.cause }.last()
        return root.stackTrace
            // Extensions and helpers span many packages, so keep every non-runtime frame.
            .filter { frame -> RUNTIME_PACKAGES.none { frame.className.startsWith(it) } }
            .take(limit)
            .joinToString("; ") { "${it.className.substringAfterLast('.')}.${it.methodName}:${it.lineNumber}" }
    }

    private fun logExtensionFailure(e: Throwable) {
        // The server gave up and CallGuard interrupted the call: not the extension's failure.
        if (io.grpc.Context.current().isCancelled) {
            logger.info { "extension call abandoned by the server (${compactCause(e)})" }
            return
        }
        if (verboseErrors) {
            logger.error(e) { "extension call failed" }
            return
        }
        val (code, human) = SourceErrors.classify(e)
        if (code != SourceErrors.INTERNAL) {
            val where = if (generateSequence(e) { it.cause }.any { it is NullPointerException }) appFrames(e) else ""
            logger.warn {
                "extension call failed [$code]: $human (${compactCause(e)})" + if (where.isNotEmpty()) " @ $where" else ""
            }
            return
        }
        val where = appFrames(e)
        val msg = "extension call failed: ${compactCause(e)}" + if (where.isNotEmpty()) " @ $where" else ""
        logger.error { msg }
    }

    override fun loadExtensions(
        request: Sandbox.LoadExtensionsRequest,
        responseObserver: StreamObserver<Sandbox.ExtensionList>,
    ) {
        try {
            val dispatcher = Dispatchers.IO.limitedParallelism(8)
            val results = runBlocking {
                request.extensionsList.map { toLoad ->
                    async(dispatcher) {
                        toLoad to runCatching { registry.install(File(toLoad.jarPath), toLoad.extensionId) }
                    }
                }.map { it.await() }
            }
            val builder = Sandbox.ExtensionList.newBuilder()
            results.forEach { (toLoad, result) ->
                result.onSuccess { loaded -> loaded.forEach { builder.addExtensions(toExtensionProto(it)) } }
                    .onFailure { e -> logger.error(e) { "failed to load extension ${toLoad.extensionId}" } }
            }
            responseObserver.onNext(builder.build())
            responseObserver.onCompleted()
        } catch (e: Exception) {
            logger.error(e) { "load extensions failed" }
            responseObserver.onError(internal(e))
        }
    }

    override fun listLoadedExtensions(
        request: Sandbox.Empty,
        responseObserver: StreamObserver<Sandbox.ExtensionList>,
    ) {
        val builder = Sandbox.ExtensionList.newBuilder()
        registry.list().forEach { ext -> builder.addExtensions(toExtensionProto(ext)) }
        responseObserver.onNext(builder.build())
        responseObserver.onCompleted()
    }

    override fun unloadExtension(
        request: Sandbox.ExtensionRequest,
        responseObserver: StreamObserver<Sandbox.Empty>,
    ) {
        try {
            registry.uninstall(request.extensionId)
        } catch (e: Exception) {
            responseObserver.onError(internal(e))
            return
        }
        responseObserver.onNext(Sandbox.Empty.getDefaultInstance())
        responseObserver.onCompleted()
    }

    override fun search(
        request: Sandbox.SearchRequest,
        responseObserver: StreamObserver<Sandbox.SearchResponse>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val builder = Sandbox.SearchResponse.newBuilder()
            when (val source = extension.source) {
                is HttpSource -> {
                    val filters = source.getFilterList()
                    request.filtersList.applyTo(filters)
                    val page = runBlocking { source.getSearchManga(request.page, request.query, filters) }
                    builder.setHasNextPage(page.hasNextPage)
                    page.mangas.forEach { manga ->
                        EntryModelCache.putManga(request.extensionId, manga)
                        builder.addResults(toEntrySummary(manga))
                    }
                }
                is AnimeHttpSource -> {
                    val filters = source.getFilterList()
                    with(AnimeFilterSerde) { request.filtersList.applyTo(filters) }
                    val page = runBlocking { source.getSearchAnime(request.page, request.query, filters) }
                    builder.setHasNextPage(page.hasNextPage)
                    page.animes.forEach { anime ->
                        EntryModelCache.putAnime(request.extensionId, anime)
                        builder.addResults(toEntrySummaryAnime(anime))
                    }
                }
                is NovelPlugin -> {
                    val results = source.searchNovels(request.query, request.page)
                    builder.setHasNextPage(results.isNotEmpty())
                    results.forEach { novel ->
                        builder.addResults(
                            Sandbox.EntrySummary.newBuilder()
                                .setSourceEntryId(novel.path)
                                .setTitle(novel.name)
                                .setCoverUrl(novel.cover ?: "")
                                .build(),
                        )
                    }
                }
                else -> throw IllegalStateException("extension ${request.extensionId} is not searchable")
            }
            responseObserver.onNext(builder.build())
            responseObserver.onCompleted()
        } catch (e: UnsupportedOperationException) {
            logger.info { "extension ${request.extensionId} has no search, returning empty page" }
            responseObserver.onNext(Sandbox.SearchResponse.newBuilder().setHasNextPage(false).build())
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            // Classified like other calls so callers can tell "no results" from "blocked or offline".
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    override fun getSourcePreferences(
        request: Sandbox.GetSourcePreferencesRequest,
        responseObserver: StreamObserver<Sandbox.GetSourcePreferencesResponse>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val prefs = SourcePrefSerde.harvest(extension.source)
            responseObserver.onNext(
                Sandbox.GetSourcePreferencesResponse.newBuilder().addAllPreferences(prefs).build(),
            )
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    override fun setSourcePreference(
        request: Sandbox.SetSourcePreferenceRequest,
        responseObserver: StreamObserver<Sandbox.Empty>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            SourcePrefSerde.apply(extension.source, request.key, request.value)
            responseObserver.onNext(Sandbox.Empty.getDefaultInstance())
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    override fun browserCookies(
        request: Sandbox.BrowserCookiesRequest,
        responseObserver: StreamObserver<Sandbox.BrowserCookiesResponse>,
    ) {
        try {
            val store = org.koin.core.context.GlobalContext.get().get<eu.kanade.tachiyomi.network.NetworkHelper>().cookieStore
            val state = BrowserSessions.exchange(store, request.url, request.stateJson, request.apply)
            responseObserver.onNext(Sandbox.BrowserCookiesResponse.newBuilder().setStateJson(state).build())
            responseObserver.onCompleted()
        } catch (e: kotlinx.serialization.SerializationException) {
            responseObserver.onError(Status.INVALID_ARGUMENT.withDescription("invalid browser state").asRuntimeException())
        } catch (e: IllegalArgumentException) {
            responseObserver.onError(Status.INVALID_ARGUMENT.withDescription(e.message).asRuntimeException())
        } catch (e: Throwable) {
            responseObserver.onError(internal(e))
        }
    }

    override fun getFilterList(
        request: Sandbox.GetFilterListRequest,
        responseObserver: StreamObserver<Sandbox.GetFilterListResponse>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val nodes = when (val source = extension.source) {
                is HttpSource -> source.getFilterList().toProto()
                is AnimeHttpSource -> with(AnimeFilterSerde) { source.getFilterList().toProto() }
                else -> emptyList()
            }
            val response = Sandbox.GetFilterListResponse.newBuilder().addAllFilters(nodes).build()
            responseObserver.onNext(response)
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    @Suppress("DEPRECATION")
    override fun getPopularManga(
        request: Sandbox.BrowseRequest,
        responseObserver: StreamObserver<Sandbox.SearchResponse>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val builder = Sandbox.SearchResponse.newBuilder()
            when (val source = extension.source) {
                is HttpSource -> {
                    val page = runBlocking { source.getPopularManga(request.page) }
                    builder.setHasNextPage(page.hasNextPage)
                    page.mangas.forEach { manga ->
                        EntryModelCache.putManga(request.extensionId, manga)
                        builder.addResults(toEntrySummary(manga))
                    }
                }
                is AnimeHttpSource -> {
                    val page = runBlocking { source.getPopularAnime(request.page) }
                    builder.setHasNextPage(page.hasNextPage)
                    page.animes.forEach { anime ->
                        EntryModelCache.putAnime(request.extensionId, anime)
                        builder.addResults(toEntrySummaryAnime(anime))
                    }
                }
                is NovelPlugin -> {
                    val results = source.popularNovels(request.page)
                    builder.setHasNextPage(results.isNotEmpty())
                    results.forEach { novel ->
                        builder.addResults(
                            Sandbox.EntrySummary.newBuilder()
                                .setSourceEntryId(novel.path)
                                .setTitle(novel.name)
                                .setCoverUrl(novel.cover ?: "")
                                .build(),
                        )
                    }
                }
                else -> throw IllegalStateException("extension ${request.extensionId} does not support popular listing")
            }
            responseObserver.onNext(builder.build())
            responseObserver.onCompleted()
        } catch (e: UnsupportedOperationException) {

            logger.debug { "extension ${request.extensionId} has no popular listing, returning empty page" }
            responseObserver.onNext(Sandbox.SearchResponse.newBuilder().setHasNextPage(false).build())
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            if (SourceErrors.isExpected(e)) {
                responseObserver.onNext(Sandbox.SearchResponse.newBuilder().setHasNextPage(false).build())
                responseObserver.onCompleted()
            } else {
                responseObserver.onError(internal(e))
            }
        }
    }

    @Suppress("DEPRECATION")
    override fun getLatestUpdates(
        request: Sandbox.BrowseRequest,
        responseObserver: StreamObserver<Sandbox.SearchResponse>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val builder = Sandbox.SearchResponse.newBuilder()
            when (val source = extension.source) {
                is HttpSource -> {
                    val page = runBlocking { source.getLatestUpdates(request.page) }
                    builder.setHasNextPage(page.hasNextPage)
                    page.mangas.forEach { manga ->
                        EntryModelCache.putManga(request.extensionId, manga)
                        builder.addResults(toEntrySummary(manga))
                    }
                }
                is AnimeHttpSource -> {
                    val page = runBlocking { source.getLatestUpdates(request.page) }
                    builder.setHasNextPage(page.hasNextPage)
                    page.animes.forEach { anime ->
                        EntryModelCache.putAnime(request.extensionId, anime)
                        builder.addResults(toEntrySummaryAnime(anime))
                    }
                }

                is NovelPlugin -> builder.setHasNextPage(false)
                else -> throw IllegalStateException("extension ${request.extensionId} does not support latest updates")
            }
            responseObserver.onNext(builder.build())
            responseObserver.onCompleted()
        } catch (e: UnsupportedOperationException) {

            logger.info { "extension ${request.extensionId} has no latest-updates listing, returning empty page" }
            responseObserver.onNext(Sandbox.SearchResponse.newBuilder().setHasNextPage(false).build())
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            if (SourceErrors.isExpected(e)) {
                responseObserver.onNext(Sandbox.SearchResponse.newBuilder().setHasNextPage(false).build())
                responseObserver.onCompleted()
            } else {
                responseObserver.onError(internal(e))
            }
        }
    }

    private fun mangaStub(extensionId: String, url: String): SManga =
        EntryModelCache.getManga(extensionId, url)?.apply { this.url = url }
            ?: SManga.create().apply {
                this.url = url
                title = ""
                EntryModelCache.mangaMemo(extensionId, url)?.let { memo = it }
            }

    private fun animeStub(extensionId: String, url: String): SAnime =
        EntryModelCache.getAnime(extensionId, url)?.apply { this.url = url }
            ?: SAnime.create().apply {
                this.url = url
                title = ""
                EntryModelCache.animeMemo(extensionId, url)?.let { memo = it }
            }

    private fun chapterStub(extensionId: String, entryId: String, url: String): SChapter =
        EntryModelCache.getChapter(extensionId, entryId, url)?.apply { this.url = url }
            ?: SChapter.create().apply {
                this.url = url
                name = ""
                EntryModelCache.chapterMemo(extensionId, entryId, url)?.let { memo = it }
            }

    private fun episodeStub(extensionId: String, entryId: String, url: String): SEpisode =
        EntryModelCache.getEpisode(extensionId, entryId, url)?.apply { this.url = url }
            ?: SEpisode.create().apply {
                this.url = url
                name = ""
                EntryModelCache.episodeMemo(extensionId, entryId, url)?.let { memo = it }
            }

    override fun getDetails(
        request: Sandbox.EntryRequest,
        responseObserver: StreamObserver<Sandbox.EntryDetails>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val details = when (val source = extension.source) {
                is NovelPlugin -> toEntryDetailsNovel(source.parseNovel(request.sourceEntryId), source)
                is AnimeHttpSource -> {
                    val stub = animeStub(request.extensionId, request.sourceEntryId)
                    val update = runBlocking {
                        withEntryLock(request.extensionId, request.sourceEntryId) {
                            source.getAnimeEpisodeUpdate(stub, emptyList(), fetchDetails = true, fetchEpisodes = false)
                        }
                    }
                    stub.mergeDetailsFrom(update.anime)
                    EntryModelCache.putAnime(request.extensionId, stub)
                    toEntryDetailsAnime(stub, source)
                }
                is HttpSource -> {
                    val stub = mangaStub(request.extensionId, request.sourceEntryId)
                    val update = runBlocking {
                        withEntryLock(request.extensionId, request.sourceEntryId) {
                            source.getMangaUpdate(stub, emptyList(), fetchDetails = true, fetchChapters = false)
                        }
                    }
                    stub.mergeDetailsFrom(update.manga)
                    EntryModelCache.putManga(request.extensionId, stub)
                    toEntryDetails(stub, source)
                }
                else -> throw IllegalStateException("extension ${request.extensionId} has no details API")
            }
            responseObserver.onNext(details)
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    override fun getEntryUrl(
        request: Sandbox.EntryRequest,
        responseObserver: StreamObserver<Sandbox.EntryUrl>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val url = when (val source = extension.source) {
                is NovelPlugin -> source.novelUrl(request.sourceEntryId)
                is AnimeHttpSource -> source.getAnimeUrl(animeStub(request.extensionId, request.sourceEntryId))
                is HttpSource -> source.getMangaUrl(mangaStub(request.extensionId, request.sourceEntryId))
                else -> ""
            }
            responseObserver.onNext(Sandbox.EntryUrl.newBuilder().setUrl(url).build())
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    // Sources reject overlapping updates per title, and the server asks for details and chapters at once.
    private val entryLocks = java.util.concurrent.ConcurrentHashMap<String, Mutex>()

    private suspend fun <T> withEntryLock(extensionId: String, entryId: String, block: suspend () -> T): T =
        entryLocks.computeIfAbsent("$extensionId\u0000$entryId") { Mutex() }.withLock { block() }

    override fun getChapters(
        request: Sandbox.EntryRequest,
        responseObserver: StreamObserver<Sandbox.ChapterList>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        try {
            val list = when (val source = extension.source) {
                is NovelPlugin -> {
                    val novel = source.parseNovel(request.sourceEntryId)
                    val builder = Sandbox.ChapterList.newBuilder()
                    novel.chapters.forEach { chapter -> builder.addChapters(toChapterSummaryNovel(chapter)) }
                    builder.build()
                }
                is HttpSource -> {
                    val stub = mangaStub(request.extensionId, request.sourceEntryId)
                    val update = runBlocking {
                        withEntryLock(request.extensionId, request.sourceEntryId) {
                            source.getMangaUpdate(stub, emptyList(), fetchDetails = false, fetchChapters = true)
                        }
                    }
                    val builder = Sandbox.ChapterList.newBuilder()
                    update.chapters.forEach { chapter ->
                        EntryModelCache.putChapter(request.extensionId, request.sourceEntryId, chapter)
                        builder.addChapters(toChapterSummary(chapter))
                    }
                    builder.build()
                }
                else -> throw IllegalStateException("extension ${request.extensionId} has no chapter API")
            }
            responseObserver.onNext(list)
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    override fun getPages(
        request: Sandbox.ChapterRequest,
        responseObserver: StreamObserver<Sandbox.PageList>,
    ) {
        handle(responseObserver, request.extensionId) { source ->
            val chapter: SChapter = chapterStub(request.extensionId, request.sourceEntryId, request.sourceChapterId)
            val pages = runBlocking {
                val pageList = source.getPageList(chapter)
                val urls = resolvePageURLs(pageList) { source.getImageUrl(it) }
                pageList.zip(urls).map { (page, url) ->
                    page.imageUrl = url
                    PageRequests.remember(request.extensionId, source.resolveImageRequest(page))
                }
            }
            val builder = Sandbox.PageList.newBuilder()
            pages.forEach { builder.addPageUrls(it) }
            builder.build()
        }
    }

    override fun getChapterText(
        request: Sandbox.ChapterRequest,
        responseObserver: StreamObserver<Sandbox.TextContent>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        if (extension.contentType != ContentType.NOVEL) {
            responseObserver.onError(unimplemented())
            return
        }
        try {
            val text = when (val source = extension.source) {
                is NovelPlugin -> source.parseChapter(request.sourceChapterId)
                is HttpSource -> runBlocking {
                    val chapter = chapterStub(request.extensionId, request.sourceEntryId, request.sourceChapterId)
                    NovelSources.chapterText(source, source.getPageList(chapter))
                }
                else -> throw IllegalStateException("extension ${request.extensionId} has no text API")
            }
            responseObserver.onNext(
                Sandbox.TextContent.newBuilder().setContent(text).setFormat("html").build(),
            )
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    override fun getEpisodes(
        request: Sandbox.EntryRequest,
        responseObserver: StreamObserver<Sandbox.EpisodeList>,
    ) {
        handleAnime(responseObserver, request.extensionId) { source ->
            val stub = animeStub(request.extensionId, request.sourceEntryId)
            val update = runBlocking {
                withEntryLock(request.extensionId, request.sourceEntryId) {
                    source.getAnimeEpisodeUpdate(stub, emptyList(), fetchDetails = false, fetchEpisodes = true)
                }
            }
            val builder = Sandbox.EpisodeList.newBuilder()
            update.episodes.forEach { episode ->
                EntryModelCache.putEpisode(request.extensionId, request.sourceEntryId, episode)
                builder.addEpisodes(toEpisodeSummary(episode))
            }
            builder.build()
        }
    }

    override fun getSeasons(
        request: Sandbox.EntryRequest,
        responseObserver: StreamObserver<Sandbox.SeasonList>,
    ) {
        handleAnime(responseObserver, request.extensionId) { source ->
            // Only asked for titles whose details had seasons; the cached model may be gone.
            val stub = animeStub(request.extensionId, request.sourceEntryId).apply { fetch_type = FetchType.Seasons }
            val update = runBlocking {
                withEntryLock(request.extensionId, request.sourceEntryId) {
                    source.getAnimeSeasonUpdate(stub, emptyList(), fetchDetails = false, fetchSeasons = true)
                }
            }
            val builder = Sandbox.SeasonList.newBuilder()
            update.seasons.forEach { season ->
                EntryModelCache.putAnime(request.extensionId, season)
                builder.addSeasons(toEntryDetailsAnime(season, source))
            }
            builder.build()
        }
    }

    override fun getVideoStream(
        request: Sandbox.EpisodeRequest,
        responseObserver: StreamObserver<Sandbox.StreamInfo>,
    ) {
        handleAnime(responseObserver, request.extensionId) { source ->
            val episode: SEpisode = episodeStub(request.extensionId, request.sourceEntryId, request.sourceEpisodeId)
            val videos = runBlocking { AnimeVideoLoader.loadVideos(source, episode) }
            if (videos.isEmpty()) {
                throw IllegalStateException("no videos returned for episode ${request.sourceEpisodeId}")
            }
            val preferred = videos.firstOrNull { it.preferred }
                ?: videos.firstOrNull { it.videoUrl.contains("localhost") || it.videoUrl.contains("127.0.0.1") }
                ?: videos.first()
            logger.info {
                "getVideoStream ${request.sourceEpisodeId}: ${videos.size} source(s), " +
                    "subs=${videos.sumOf { it.subtitleTracks.size }} " +
                    "audio=${videos.sumOf { it.audioTracks.size }} " +
                    "timestamps=${preferred.timestamps.size}"
            }
            toStreamInfo(preferred, videos, source)
        }
    }

    override fun getImageBytes(
        request: Sandbox.ImageRequest,
        responseObserver: StreamObserver<Sandbox.ImageData>,
    ) {
        val extension = registry.get(request.extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(request.extensionId))
            return
        }
        val (client, headers) = when (val s = extension.source) {
            is HttpSource -> s.client to s.headers
            is AnimeHttpSource -> s.client to s.headers
            // Browsers send the origin with a trailing slash; Referer-checking sites expect it.
            is NovelPlugin -> NovelJsBridge.client to okhttp3.Headers.headersOf("Referer", s.site.trimEnd('/') + "/")
            else -> {
                responseObserver.onError(internal(IllegalStateException("extension ${request.extensionId} has no HTTP client")))
                return
            }
        }
        try {
            // Each image is held whole until sent, so cap how many are in flight.
            imageFetches.acquire()
        } catch (e: InterruptedException) {
            responseObserver.onError(internal(e))
            return
        }
        try {
            val response = runBlocking {
                val pageRequest = PageRequests.get(request.extensionId, request.imageUrl)
                client.newCall(pageRequest ?: GET(request.imageUrl, headers)).awaitSuccess()
            }
            val data = response.use { resp ->
                val bytes = resp.body.bytes()
                val contentType = resp.header("Content-Type") ?: "image/jpeg"
                Sandbox.ImageData.newBuilder()
                    // Wrapped, not copied: nothing else holds the array.
                    .setData(UnsafeByteOperations.unsafeWrap(bytes))
                    .setContentType(contentType)
                    .build()
            }
            responseObserver.onNext(data)
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        } finally {
            imageFetches.release()
        }
    }

    private fun <T> handle(
        responseObserver: StreamObserver<T>,
        extensionId: String,
        block: (HttpSource) -> T,
    ) {
        val extension = registry.get(extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(extensionId))
            return
        }
        try {
            val httpSource = extension.source as? HttpSource
                ?: return responseObserver.onError(internal(IllegalStateException("extension $extensionId is not an HttpSource")))
            responseObserver.onNext(block(httpSource))
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    private fun <T> handleAnime(
        responseObserver: StreamObserver<T>,
        extensionId: String,
        block: (AnimeHttpSource) -> T,
    ) {
        val extension = registry.get(extensionId)
        if (extension == null) {
            responseObserver.onError(notFound(extensionId))
            return
        }
        try {
            val animeSource = extension.source as? AnimeHttpSource
                ?: return responseObserver.onError(internal(IllegalStateException("extension $extensionId is not an AnimeHttpSource")))
            responseObserver.onNext(block(animeSource))
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logExtensionFailure(e)
            responseObserver.onError(internal(e))
        }
    }

    private fun toContentTypeProto(contentType: ContentType): Sandbox.ContentType =
        when (contentType) {
            ContentType.MANGA -> Sandbox.ContentType.MANGA
            ContentType.ANIME -> Sandbox.ContentType.ANIME
            ContentType.NOVEL -> Sandbox.ContentType.NOVEL
        }

    private fun extensionSupportsLatest(source: Any): Boolean =
        when (source) {
            is eu.kanade.tachiyomi.source.Source -> source.supportsLatest
            is eu.kanade.tachiyomi.animesource.AnimeSource -> source.supportsLatest
            else -> false
        }

    private fun extensionSourceId(source: Any): Long =
        when (source) {
            is eu.kanade.tachiyomi.source.Source -> source.id
            is eu.kanade.tachiyomi.animesource.AnimeSource -> source.id
            else -> 0L
        }

    private fun toExtensionProto(ext: LoadedExtension): Sandbox.Extension =
        Sandbox.Extension.newBuilder()
            .setId(ext.id)
            .setName(ext.packageName)
            .setContentType(toContentTypeProto(ext.contentType))
            .setLang(extensionLang(ext.source))
            .setSupportsLatest(extensionSupportsLatest(ext.source))
            .setSourceId(extensionSourceId(ext.source))
            .setBaseUrl(extensionBaseUrl(ext.source))
            .build()

    private fun extensionBaseUrl(source: Any): String =
        runCatching {
            when (source) {
                is eu.kanade.tachiyomi.source.online.HttpSource -> source.baseUrl
                is eu.kanade.tachiyomi.animesource.online.AnimeHttpSource -> source.baseUrl
                is tsunagu.novel.NovelPlugin -> source.site
                else -> ""
            }
        }.getOrDefault("")

    private fun splitGenres(genre: String?): List<String> =
        genre.orEmpty().split(Regex("[,;/|]"))
            .map { it.trim() }
            .filter { it.isNotEmpty() }

    private fun toEntrySummary(manga: SManga): Sandbox.EntrySummary =
        Sandbox.EntrySummary.newBuilder()
            .setSourceEntryId(manga.url)
            .setTitle(manga.title)
            .setCoverUrl(manga.thumbnail_url ?: "")
            .addAllGenres(splitGenres(manga.genre))
            .build()

    private fun toEntrySummaryAnime(anime: SAnime): Sandbox.EntrySummary =
        Sandbox.EntrySummary.newBuilder()
            .setSourceEntryId(anime.url)
            .setTitle(anime.title)
            .setCoverUrl(anime.thumbnail_url ?: "")
            .addAllGenres(splitGenres(anime.genre))
            .build()

    private fun mangaStatusToString(status: Int): String =
        when (status) {
            SManga.ONGOING -> "Ongoing"
            SManga.COMPLETED -> "Completed"
            SManga.LICENSED -> "Licensed"
            SManga.PUBLISHING_FINISHED -> "Publishing Finished"
            SManga.CANCELLED -> "Cancelled"
            SManga.ON_HIATUS -> "On Hiatus"
            else -> ""
        }

    private fun SManga.mergeDetailsFrom(from: SManga) {
        fun <T> orNull(get: () -> T): T? =
            try { get() } catch (_: UninitializedPropertyAccessException) { null }

        orNull { from.url }?.takeIf { it.isNotBlank() }?.let { url = it }
        orNull { from.title }?.takeIf { it.isNotBlank() }?.let { title = it }
        from.artist?.let { artist = it }
        from.author?.let { author = it }
        from.description?.let { description = it }
        from.genre?.let { genre = it }
        if (from.status != SManga.UNKNOWN) status = from.status
        from.thumbnail_url?.let { thumbnail_url = it }
        from.memo?.let { if (it.isNotEmpty()) memo = it }
        initialized = true
    }

    private fun toEntryDetails(manga: SManga, source: HttpSource): Sandbox.EntryDetails =
        Sandbox.EntryDetails.newBuilder()
            .setSourceEntryId(manga.url)
            .setTitle(manga.title)
            .setDescription(manga.description ?: "")
            .setCoverUrl(manga.thumbnail_url ?: "")
            .addAllAuthors(listOfNotNull(manga.author).filter { it.isNotBlank() })
            .addAllGenres(splitGenres(manga.genre))
            .setStatus(mangaStatusToString(manga.status))
            .addAllArtists(listOfNotNull(manga.artist).filter { it.isNotBlank() })
            .setWebUrl(runCatching { source.getMangaUrl(manga) }.getOrDefault(""))
            .build()

    private fun toEntryDetailsNovel(novel: SourceNovel, source: NovelPlugin): Sandbox.EntryDetails =
        Sandbox.EntryDetails.newBuilder()
            .setSourceEntryId(novel.path)
            .setTitle(novel.name)
            .setDescription(novel.summary ?: "")
            .setCoverUrl(novel.cover ?: "")
            .addAllAuthors(listOfNotNull(novel.author))
            .addAllGenres(splitGenres(novel.genres))
            .setStatus(novel.status ?: "")
            .setWebUrl(runCatching { source.novelUrl(novel.path) }.getOrDefault(""))
            .build()
    private fun animeStatusToString(status: Int): String =
        when (status) {
            SAnime.ONGOING -> "Ongoing"
            SAnime.COMPLETED -> "Completed"
            SAnime.LICENSED -> "Licensed"
            SAnime.PUBLISHING_FINISHED -> "Publishing Finished"
            SAnime.CANCELLED -> "Cancelled"
            SAnime.ON_HIATUS -> "On Hiatus"
            SAnime.UPCOMING -> "Upcoming"
            else -> ""
        }

    private fun SAnime.mergeDetailsFrom(from: SAnime) {
        fun <T> orNull(get: () -> T): T? =
            try { get() } catch (_: UninitializedPropertyAccessException) { null }

        orNull { from.url }?.takeIf { it.isNotBlank() }?.let { url = it }
        orNull { from.title }?.takeIf { it.isNotBlank() }?.let { title = it }
        from.artist?.let { artist = it }
        from.author?.let { author = it }
        from.description?.let { description = it }
        from.genre?.let { genre = it }
        if (from.status != 0) status = from.status
        from.thumbnail_url?.let { thumbnail_url = it }
        fetch_type = from.fetch_type
        season_number = from.season_number
        from.memo?.let { if (it.isNotEmpty()) memo = it }
        initialized = true
    }

    private fun toEntryDetailsAnime(anime: SAnime, source: AnimeHttpSource): Sandbox.EntryDetails =
        Sandbox.EntryDetails.newBuilder()
            .setSourceEntryId(anime.url)
            .setTitle(anime.title)
            .setDescription(anime.description ?: "")
            .setCoverUrl(anime.thumbnail_url ?: "")
            .addAllAuthors(listOfNotNull(anime.author))
            .addAllGenres(splitGenres(anime.genre))
            .setStatus(animeStatusToString(anime.status))
            .setHasSeasons(anime.fetch_type == FetchType.Seasons)
            .setWebUrl(runCatching { source.getAnimeUrl(anime) }.getOrDefault(""))
            .build()

    private fun toChapterSummary(chapter: SChapter): Sandbox.ChapterSummary =
        Sandbox.ChapterSummary.newBuilder()
            .setSourceChapterId(chapter.url)
            .setName(chapter.name)
            // toDouble() widens the Float (19.1f to 19.100000381...); its shortest string keeps the intended value.
            .setNumber(chapter.chapter_number.toString().toDouble())
            .setUploadTimestamp(chapter.date_upload)
            .setScanlator(chapter.scanlator ?: "")
            .build()

    private fun toChapterSummaryNovel(chapter: ChapterItem): Sandbox.ChapterSummary =
        Sandbox.ChapterSummary.newBuilder()
            .setSourceChapterId(chapter.path)
            .setName(chapter.name)
            .setNumber(chapter.chapterNumber ?: 0.0)
            .setUploadTimestamp(0)
            .build()

    private fun toEpisodeSummary(episode: SEpisode): Sandbox.EpisodeSummary =
        Sandbox.EpisodeSummary.newBuilder()
            .setSourceEpisodeId(episode.url)
            .setName(episode.name)
            .setNumber(episode.episode_number.toDouble())
            .setUploadTimestamp(episode.date_upload)
            .setScanlator(episode.scanlator ?: "")
            .build()

    private val resolutionRe = Regex("""(\d{3,4})\s*[pP]""")

    private fun parseResolution(video: Video): Int =
        video.resolution ?: resolutionRe.find(video.videoTitle)?.groupValues?.get(1)?.toIntOrNull() ?: 0

    private fun subtitleProtos(video: Video): List<Sandbox.SubtitleTrack> =
        video.subtitleTracks.map {
            Sandbox.SubtitleTrack.newBuilder().setUrl(it.url).setLang(it.lang).build()
        }

    private fun headerMap(video: Video, source: AnimeHttpSource): Map<String, String> {
        val headers = (video.headers?.let { h -> h.names().associateWith { h[it] ?: "" } } ?: emptyMap()).toMutableMap()
        val url = video.videoUrl.toHttpUrlOrNull() ?: return headers
        if (headers.keys.none { it.equals("Cookie", ignoreCase = true) }) {
            val cookies = source.client.cookieJar.loadForRequest(url)
            if (cookies.isNotEmpty()) headers["Cookie"] = cookies.joinToString("; ") { "${it.name}=${it.value}" }
        }
        val store = org.koin.core.context.GlobalContext.get().get<eu.kanade.tachiyomi.network.NetworkHelper>().cookieStore
        store.userAgent(url)?.let { agent ->
            headers.keys.filter { it.equals("User-Agent", ignoreCase = true) }.forEach(headers::remove)
            headers["User-Agent"] = agent
        }
        return headers
    }

    private fun toStreamInfo(preferred: Video, all: List<Video>, source: AnimeHttpSource): Sandbox.StreamInfo {
        val builder = Sandbox.StreamInfo.newBuilder()
            .setStreamUrl(preferred.videoUrl)
            .setQuality(preferred.videoTitle)

        builder.addAllSubtitles(subtitleProtos(preferred))
        headerMap(preferred, source).forEach { (k, v) -> builder.putHeaders(k, v) }

        all.forEach { v ->
            val src = Sandbox.VideoSource.newBuilder()
                .setUrl(v.videoUrl)
                .setLabel(v.videoTitle)
                .setResolution(parseResolution(v))
                .setPreferred(v === preferred || v.preferred)
                .addAllSubtitles(subtitleProtos(v))
            headerMap(v, source).forEach { (k, value) -> src.putHeaders(k, value) }
            builder.addSources(src.build())
        }

        preferred.audioTracks.forEach { t ->
            builder.addAudioTracks(
                Sandbox.AudioTrack.newBuilder().setUrl(t.url).setLang(t.lang).build(),
            )
        }

        preferred.timestamps.forEach { ts ->
            builder.addTimestamps(
                Sandbox.SkipTimestamp.newBuilder()
                    .setStartMs((ts.start * 1000).toLong())
                    .setEndMs((ts.end * 1000).toLong())
                    .setName(ts.name)
                    .setType(ts.type.name.uppercase())
                    .build(),
            )
        }

        return builder.build()
    }

    override fun peekExtension(
        request: Sandbox.PeekExtensionRequest,
        responseObserver: StreamObserver<Sandbox.ExtensionMetadata>,
    ) {
        try {
            val sourceFile = File(request.filePath)
            if (!sourceFile.exists()) {
                responseObserver.onError(
                    StatusRuntimeException(Status.NOT_FOUND.withDescription("file not found: ${request.filePath}")),
                )
                return
            }

            val ext = sourceFile.extension.ifBlank { "apk" }
            // Store sideloaded .js under its plugin id.
            val packageName = ExtensionLoader.peekPackageName(sourceFile)

            val loaded = registry.install(sourceFile, packageName).first()

            val lang = extensionLang(loaded.source)
            val name = extensionName(loaded.source) ?: loaded.packageName

            val metadata = Sandbox.ExtensionMetadata.newBuilder()
                .setPackageName(loaded.packageName)
                .setName(name)
                .setContentType(toContentTypeProto(loaded.contentType))
                .setLang(lang)
                .build()

            responseObserver.onNext(metadata)
            responseObserver.onCompleted()
        } catch (e: Throwable) {
            logger.error(e) { "peek extension failed" }
            responseObserver.onError(internal(e))
        }
    }

    private fun extensionLang(source: Any): String =
        when (source) {
            is eu.kanade.tachiyomi.source.CatalogueSource -> source.lang
            is eu.kanade.tachiyomi.animesource.AnimeCatalogueSource -> source.lang
            else -> "all"
        }

    private fun extensionName(source: Any): String? =
        when (source) {
            is eu.kanade.tachiyomi.source.Source -> source.name
            is eu.kanade.tachiyomi.animesource.AnimeSource -> source.name
            else -> null
        }

    private fun notFound(extensionId: String) =
        StatusRuntimeException(Status.NOT_FOUND.withDescription("extension not found: $extensionId"))

    private fun internal(e: Throwable) = SourceErrors.toStatus(e)

    private fun unimplemented() = StatusRuntimeException(Status.UNIMPLEMENTED)
}
