package tsunagu.loader

import com.googlecode.d2j.dex.Dex2jar
import com.googlecode.d2j.reader.MultiDexFileReader
import com.googlecode.dex2jar.tools.BaksmaliBaseDexExceptionHandler
import io.github.oshai.kotlinlogging.KotlinLogging
import java.io.File
import java.nio.file.FileSystems
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.StandardCopyOption
import java.security.MessageDigest
import java.util.UUID
import java.util.zip.ZipInputStream

class Dex2JarConversionException(message: String) : Exception(message)

object Dex2JarConverter {
    private val logger = KotlinLogging.logger {}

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

    // outputJar must not exist yet.
    private fun convertTo(apk: ByteArray, outputJar: Path): Boolean {
        val reader = NewInstanceOwners(MultiDexFileReader.open(apk))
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
        copyResources(apk, outputJar)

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

    // Extensions read their bundled files (assets, Java resources) through the classloader, as on Android.
    private fun copyResources(apk: ByteArray, jar: Path) {
        FileSystems.newFileSystem(jar).use { fs ->
            ZipInputStream(apk.inputStream()).use { zip ->
                generateSequence { zip.nextEntry }
                    .filter { !it.isDirectory && isResource(it.name) }
                    .forEach { entry ->
                        val target = fs.getPath("/", entry.name)
                        if (Files.exists(target)) return@forEach
                        target.parent?.let(Files::createDirectories)
                        Files.copy(zip, target)
                    }
            }
        }
    }

    // The APK's signature covers files the jar no longer has, so the JVM would reject it.
    private fun isResource(name: String): Boolean = !DEX.matches(name) && !SIGNATURE.matches(name)

    private val DEX = Regex("""classes\d*\.dex""")
    private val SIGNATURE = Regex("""META-INF/([^/]+\.(SF|RSA|DSA|EC)|MANIFEST\.MF)""", RegexOption.IGNORE_CASE)
}
