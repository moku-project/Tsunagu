package tsunagu.loader

import com.googlecode.d2j.dex.Dex2jar
import com.googlecode.d2j.reader.MultiDexFileReader
import com.googlecode.dex2jar.tools.BaksmaliBaseDexExceptionHandler
import io.github.oshai.kotlinlogging.KotlinLogging
import java.io.File
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.StandardCopyOption
import java.security.MessageDigest
import java.util.UUID

class Dex2JarConversionException(message: String) : Exception(message)

/**
 * Turns an extension's APK into a jar the JVM can load. Converting is slow and takes a lot of memory for a
 * moment, so converted jars are kept in [cacheDir] by the APK's contents and this sandbox build: an
 * extension is converted once, not on every start of the sandbox.
 */
object Dex2JarConverter {
    private val logger = KotlinLogging.logger {}

    /** Where converted jars are kept between runs; without one each conversion goes to a temporary file. */
    @Volatile
    var cacheDir: File? = null

    private const val CONVERTING = "converting-"

    // A different sandbox build may convert differently (BytecodeEditor's fixes), so its jars aren't reused.
    private val buildId: String by lazy {
        runCatching {
            val jar = File(Dex2JarConverter::class.java.protectionDomain.codeSource.location.toURI())
            "${jar.length()}-${jar.lastModified()}"
        }.getOrDefault("dev")
    }

    fun convert(apkFile: File): File {
        val apk = apkFile.readBytes()
        val dir = cacheDir ?: return tempJar().also { convertTo(apk, it.toPath()) }
        val cached = File(dir, cacheName(apk))
        if (cached.isFile) return cached
        dir.mkdirs()
        val converting = File(dir, "$CONVERTING${UUID.randomUUID()}.jar")
        if (!convertTo(apk, converting.toPath())) {
            // Usable but not fixed up; convert it again next time rather than keep it.
            converting.deleteOnExit()
            return converting
        }
        return try {
            Files.move(converting.toPath(), cached.toPath(), StandardCopyOption.ATOMIC_MOVE)
            cached
        } catch (e: Exception) {
            if (cached.isFile) {
                converting.delete()
                cached
            } else {
                converting.deleteOnExit()
                converting
            }
        }
    }

    /** Deletes converted jars of APKs that aren't among [apks] any more, or of an older sandbox build. */
    fun prune(apks: Collection<File>) {
        val dir = cacheDir ?: return
        val keep = apks.mapNotNull { f -> runCatching { cacheName(f.readBytes()) }.getOrNull() }.toSet()
        dir.listFiles()?.forEach { f ->
            if (f.name !in keep) runCatching { Files.deleteIfExists(f.toPath()) }
        }
    }

    private fun cacheName(apk: ByteArray): String {
        val md = MessageDigest.getInstance("SHA-256")
        md.update(apk)
        md.update(buildId.toByteArray())
        return md.digest().joinToString("") { "%02x".format(it) } + ".jar"
    }

    private fun tempJar(): File {
        val outputJar = Files.createTempFile("tsunagu-ext-", ".jar")
        Files.deleteIfExists(outputJar)
        outputJar.toFile().deleteOnExit()
        return outputJar.toFile()
    }

    /** Converts into [outputJar], which must not exist yet; false when dex2jar reported errors. */
    private fun convertTo(apk: ByteArray, outputJar: Path): Boolean {
        val reader = MultiDexFileReader.open(apk)
        val handler = BaksmaliBaseDexExceptionHandler()

        Dex2jar
            .from(reader)
            .withExceptionHandler(handler)
            .reUseReg(false)
            .topoLogicalSort()
            .skipDebug(true)
            .optimizeSynchronized(false)
            .printIR(false)
            .noCode(false)
            .skipExceptions(false)
            .dontSanitizeNames(true)
            .computeFrames(true)
            .to(outputJar)

        if (handler.hasException()) {
            val errorFile = Files.createTempFile("tsunagu-ext-error-", ".txt")
            errorFile.toFile().deleteOnExit()
            logger.error {
                """
                Detail Error Information in File $errorFile
                Please report this file to one of following link if possible (any one).
                https://sourceforge.net/p/dex2jar/tickets/
                https://bitbucket.org/pxb1988/dex2jar/issues
                https://github.com/pxb1988/dex2jar/issues
                dex2jar@googlegroups.com
                """.trimIndent()
            }
            handler.dump(errorFile, emptyArray<String>())
            return false
        }
        BytecodeEditor.fixAndroidClasses(outputJar)
        return true
    }
}
