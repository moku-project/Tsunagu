package tsunagu.loader

import org.objectweb.asm.ClassWriter
import org.objectweb.asm.Opcodes.ACC_ABSTRACT
import org.objectweb.asm.Opcodes.ACC_INTERFACE
import org.objectweb.asm.Opcodes.ACC_PUBLIC
import org.objectweb.asm.Opcodes.ACC_STATIC
import org.objectweb.asm.Opcodes.ALOAD
import org.objectweb.asm.Opcodes.BIPUSH
import org.objectweb.asm.Opcodes.DUP
import org.objectweb.asm.Opcodes.INVOKESPECIAL
import org.objectweb.asm.Opcodes.INVOKESTATIC
import org.objectweb.asm.Opcodes.IRETURN
import org.objectweb.asm.Opcodes.NEW
import org.objectweb.asm.Opcodes.POP
import org.objectweb.asm.Opcodes.RETURN
import org.objectweb.asm.Opcodes.V1_8
import java.nio.file.Files
import java.util.jar.JarEntry
import java.util.jar.JarFile
import java.util.jar.JarOutputStream
import kotlin.test.Test
import kotlin.test.assertEquals

class BytecodeFixesTest {
    private fun classBytes(name: String, superName: String, access: Int = ACC_PUBLIC, interfaces: Array<String>? = null, ctor: ((org.objectweb.asm.MethodVisitor) -> Unit)? = null): ByteArray {
        val cw = ClassWriter(ClassWriter.COMPUTE_MAXS)
        cw.visit(V1_8, access, name, null, superName, interfaces)
        ctor?.let {
            val mv = cw.visitMethod(ACC_PUBLIC, "<init>", "()V", null, null)
            mv.visitCode()
            it(mv)
            mv.visitInsn(RETURN)
            mv.visitMaxs(0, 0)
            mv.visitEnd()
        }
        cw.visitEnd()
        return cw.toByteArray()
    }

    private class BytesLoader(private val classes: Map<String, ByteArray>) : ClassLoader(null) {
        override fun findClass(name: String): Class<*> {
            val bytes = classes["${name.replace('.', '/')}.class"] ?: throw ClassNotFoundException(name)
            return defineClass(name, bytes, 0, bytes.size)
        }
    }

    @Test
    fun `a constructor R8 skipped is put back`() {
        val entries = mutableMapOf(
            "t/A.class" to classBytes("t/A", "java/lang/Object") { it.visitVarInsn(ALOAD, 0); it.visitMethodInsn(INVOKESPECIAL, "java/lang/Object", "<init>", "()V", false) },
            "t/B.class" to classBytes("t/B", "t/A"),
            // Builds an A of its own before calling past B to A, as R8 leaves it.
            "t/C.class" to classBytes("t/C", "t/B") {
                it.visitTypeInsn(NEW, "t/A"); it.visitInsn(DUP); it.visitMethodInsn(INVOKESPECIAL, "t/A", "<init>", "()V", false); it.visitInsn(POP)
                it.visitVarInsn(ALOAD, 0); it.visitMethodInsn(INVOKESPECIAL, "t/A", "<init>", "()V", false)
            },
            "assets/x.js" to "not a class".toByteArray(),
        )
        restoreSkippedConstructors(entries)
        val c = BytesLoader(entries).loadClass("t.C")
        assertEquals("t.C", c.getDeclaredConstructor().newInstance().javaClass.name)
    }

    @Test
    fun `a call to a direct superclass without that constructor reaches the one above`() {
        val entries = mutableMapOf(
            "t/A.class" to classBytes("t/A", "java/lang/Object") { it.visitVarInsn(ALOAD, 0); it.visitMethodInsn(INVOKESPECIAL, "java/lang/Object", "<init>", "()V", false) },
            "t/B.class" to classBytes("t/B", "t/A"),
            "t/C.class" to classBytes("t/C", "t/B") { it.visitVarInsn(ALOAD, 0); it.visitMethodInsn(INVOKESPECIAL, "t/B", "<init>", "()V", false) },
        )
        restoreSkippedConstructors(entries)
        assertEquals("t.C", BytesLoader(entries).loadClass("t.C").getDeclaredConstructor().newInstance().javaClass.name)
    }

    @Test
    fun `new of a class R8 left without a constructor gets one`() {
        val entries = mutableMapOf(
            "t/A.class" to classBytes("t/A", "java/lang/Object") { it.visitVarInsn(ALOAD, 0); it.visitMethodInsn(INVOKESPECIAL, "java/lang/Object", "<init>", "()V", false) },
            "t/B.class" to classBytes("t/B", "t/A"),
            "t/Maker.class" to classBytes("t/Maker", "java/lang/Object") {
                it.visitVarInsn(ALOAD, 0); it.visitMethodInsn(INVOKESPECIAL, "java/lang/Object", "<init>", "()V", false)
                it.visitTypeInsn(NEW, "t/B"); it.visitInsn(DUP); it.visitMethodInsn(INVOKESPECIAL, "t/B", "<init>", "()V", false); it.visitInsn(POP)
            },
        )
        restoreSkippedConstructors(entries)
        assertEquals("t.Maker", BytesLoader(entries).loadClass("t.Maker").getDeclaredConstructor().newInstance().javaClass.name)
    }

    @Test
    fun `a static call on an interface is marked as one`() {
        val iface = ClassWriter(ClassWriter.COMPUTE_MAXS).apply {
            visit(V1_8, ACC_PUBLIC or ACC_INTERFACE or ACC_ABSTRACT, "t/I", null, "java/lang/Object", null)
            visitMethod(ACC_PUBLIC or ACC_STATIC, "seven", "()I", null, null).apply { visitCode(); visitIntInsn(BIPUSH, 7); visitInsn(IRETURN); visitMaxs(0, 0); visitEnd() }
            visitEnd()
        }.toByteArray()
        // Dex has no interface flag on the call, so dex2jar emits a plain Methodref.
        val caller = ClassWriter(ClassWriter.COMPUTE_MAXS).apply {
            visit(V1_8, ACC_PUBLIC, "t/Caller", null, "java/lang/Object", null)
            visitMethod(ACC_PUBLIC or ACC_STATIC, "call", "()I", null, null).apply { visitCode(); visitMethodInsn(INVOKESTATIC, "t/I", "seven", "()I", false); visitInsn(IRETURN); visitMaxs(0, 0); visitEnd() }
            visitEnd()
        }.toByteArray()
        val jar = Files.createTempFile("calls", ".jar")
        try {
            JarOutputStream(Files.newOutputStream(jar)).use { out ->
                for ((name, bytes) in listOf("t/I.class" to iface, "t/Caller.class" to caller)) {
                    out.putNextEntry(JarEntry(name)); out.write(bytes); out.closeEntry()
                }
            }
            BytecodeEditor.fixAndroidClasses(jar)
            val fixed = JarFile(jar.toFile()).use { j -> j.entries().toList().associate { it.name to j.getInputStream(it).readBytes() } }
            assertEquals(7, BytesLoader(fixed).loadClass("t.Caller").getMethod("call").invoke(null))
        } finally {
            Files.deleteIfExists(jar)
        }
    }

    @Test
    fun `merge points resolve through classes the sandbox lacks`() {
        val program = mapOf(
            "t/X.class" to classBytes("t/X", "android/app/Activity"),
            "t/Y.class" to classBytes("t/Y", "android/app/Activity"),
            "t/I.class" to classBytes("t/I", "java/lang/Object", ACC_PUBLIC or ACC_INTERFACE or ACC_ABSTRACT),
            "t/Z.class" to classBytes("t/Z", "java/util/ArrayList", interfaces = arrayOf("t/I")),
        )
        val hierarchy = ClassHierarchy(program, javaClass.classLoader)
        assertEquals("android/app/Activity", hierarchy.commonSuperClass("t/X", "t/Y"))
        assertEquals("java/lang/Object", hierarchy.commonSuperClass("t/X", "java/lang/String"))
        assertEquals("java/util/AbstractList", hierarchy.commonSuperClass("t/Z", "java/util/Vector"))
        assertEquals("t/I", hierarchy.commonSuperClass("t/I", "t/Z"))
        assertEquals("java/lang/Object", hierarchy.commonSuperClass("t/I", "t/X"))
    }
}
