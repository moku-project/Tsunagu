package tsunagu.registry

import eu.kanade.tachiyomi.source.Source
import eu.kanade.tachiyomi.source.SourceFactory
import eu.kanade.tachiyomi.source.online.HttpSource
import java.io.File
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream
import kotlin.io.path.createTempDirectory
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class LangSource(override val lang: String) : HttpSource() {
    override val name = "Multi"
    override val baseUrl = "https://example.com"
    override val supportsLatest = false
}

class TwoLanguages : SourceFactory {
    override fun createSources(): List<Source> = listOf(LangSource("ja"), LangSource("en"))
}

class ExtensionRegistryTest {
    private fun extensionJar(dir: File): File {
        val jar = File(dir, "multi.jar")
        ZipOutputStream(jar.outputStream()).use { z ->
            z.putNextEntry(ZipEntry("AndroidManifest.xml"))
            z.write(
                """<manifest package="test.multi"><application><meta-data android:name="tachiyomi.extension.class" android:value="tsunagu.registry.TwoLanguages"/></application></manifest>""".toByteArray(),
            )
            z.closeEntry()
        }
        return jar
    }

    @Test
    fun everyLanguageLoadsUnderItsOwnIdAndLeavesTogether() {
        val dir = createTempDirectory().toFile()
        val extensions = File(dir, "extensions")
        val ja = "test.multi#${LangSource("ja").id}"

        val registry = ExtensionRegistry(extensions)
        val loaded = registry.install(extensionJar(dir), "test.multi")
        assertEquals(listOf("test.multi", ja), loaded.map { it.id })
        assertEquals("en", (loaded.first().source as Source).lang)

        val restarted = ExtensionRegistry(extensions).apply { loadAll() }
        assertEquals("ja", (restarted.get(ja)?.source as Source?)?.lang)
        assertNotNull(restarted.get("test.multi"))

        registry.uninstall("test.multi")
        assertNull(registry.get(ja))
        assertNull(registry.get("test.multi"))
    }
}
