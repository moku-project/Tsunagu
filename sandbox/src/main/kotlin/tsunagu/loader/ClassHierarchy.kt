package tsunagu.loader

import org.objectweb.asm.ClassReader
import org.objectweb.asm.Opcodes

// Supertypes from class headers, never loaded: extension classes often extend Android types the sandbox lacks.
internal class ClassHierarchy(
    private val program: Map<String, ByteArray>,
    private val classpath: ClassLoader,
) {
    private class Header(val superName: String?, val interfaces: List<String>, val isInterface: Boolean)

    private val headers = HashMap<String, Header>()

    /** The common superclass ASM needs at a merge point, as ClassWriter.getCommonSuperClass defines it. */
    fun commonSuperClass(type1: String, type2: String): String {
        if (type1 == type2) return type1
        if (isAssignable(type1, type2)) return type1
        if (isAssignable(type2, type1)) return type2
        if (header(type1).isInterface || header(type2).isInterface) return OBJECT
        val ancestors2 = superclasses(type2).toSet()
        return superclasses(type1).firstOrNull { it in ancestors2 } ?: OBJECT
    }

    fun isInterface(type: String): Boolean = header(type).isInterface

    private fun isAssignable(to: String, from: String): Boolean {
        val seen = HashSet<String>()
        val pending = ArrayDeque(listOf(from))
        while (pending.isNotEmpty()) {
            val type = pending.removeFirst()
            if (type == to) return true
            if (!seen.add(type)) continue
            val h = header(type)
            h.superName?.let(pending::add)
            pending.addAll(h.interfaces)
        }
        return false
    }

    private fun superclasses(type: String): Sequence<String> = generateSequence(type) { header(it).superName }

    // A type found nowhere is treated as a plain class: only its name matters until the code reaches it.
    private fun header(type: String): Header = headers.getOrPut(type) {
        val bytes = program["$type.class"] ?: classpath.getResourceAsStream("$type.class")?.use { it.readBytes() }
        if (bytes == null) {
            Header(if (type == OBJECT) null else OBJECT, emptyList(), isInterface = false)
        } else {
            val cr = ClassReader(bytes)
            Header(cr.superName, cr.interfaces.toList(), cr.access and Opcodes.ACC_INTERFACE != 0)
        }
    }

    private companion object {
        const val OBJECT = "java/lang/Object"
    }
}
