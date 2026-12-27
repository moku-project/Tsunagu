package tsunagu.loader

import org.objectweb.asm.ClassReader
import org.objectweb.asm.ClassWriter
import org.objectweb.asm.MethodVisitor
import org.objectweb.asm.Opcodes
import org.objectweb.asm.Type
import org.objectweb.asm.commons.AdviceAdapter
import org.objectweb.asm.tree.ClassNode
import org.objectweb.asm.tree.InsnNode
import org.objectweb.asm.tree.MethodInsnNode
import org.objectweb.asm.tree.MethodNode
import org.objectweb.asm.tree.VarInsnNode

// R8 drops pass-through constructors, which ART tolerates and the JVM rejects; this puts them back.
internal fun restoreSkippedConstructors(entries: MutableMap<String, ByteArray>) {
    val classes = entries.filter { (name, bytes) -> name.endsWith(".class") && BytecodeEditor.isJavaClass(bytes) }
        .values.map { bytes -> ClassNode().also { ClassReader(bytes).accept(it, ClassReader.SKIP_FRAMES) } }
        .associateBy { it.name }
    val changed = mutableSetOf<String>()

    // Adds pass-throughs up to the nearest declaring class; app classes declare what extensions were built against.
    fun declare(owner: String, desc: String) {
        val node = classes[owner] ?: return
        if (node.methods.any { it.name == "<init>" && it.desc == desc }) return
        val parent = node.superName ?: return
        declare(parent, desc)
        node.methods.add(passThroughConstructor(parent, desc))
        changed += owner
    }

    for (node in classes.values) {
        val parent = node.superName ?: continue
        for (ctor in node.methods.filter { it.name == "<init>" }) {
            val call = superConstructorCall(ctor) ?: continue
            if (call.owner == node.name) continue
            declare(parent, call.desc)
            if (call.owner != parent) {
                call.owner = parent
                changed += node.name
            }
        }
    }

    for (node in classes.values) {
        for (method in node.methods.toList()) {
            for (insn in method.instructions) {
                if (insn is MethodInsnNode && insn.opcode == Opcodes.INVOKESPECIAL && insn.name == "<init>") declare(insn.owner, insn.desc)
            }
        }
    }

    for (name in changed) {
        val cw = ClassWriter(ClassWriter.COMPUTE_MAXS)
        classes.getValue(name).accept(cw)
        entries["$name.class"] = cw.toByteArray()
    }
}

// The call that initializes this, told apart from constructing another object by ASM's own tracking.
private fun superConstructorCall(ctor: MethodNode): MethodInsnNode? {
    val calls = ctor.instructions.filterIsInstance<MethodInsnNode>()
        .filter { it.opcode == Opcodes.INVOKESPECIAL && it.name == "<init>" }
    if (calls.isEmpty()) return null
    var seen = -1
    var found: MethodInsnNode? = null
    val tracker = object : AdviceAdapter(Opcodes.ASM9, null as MethodVisitor?, ctor.access, ctor.name, ctor.desc) {
        override fun visitMethodInsn(opcodeAndSource: Int, owner: String, name: String, descriptor: String, isInterface: Boolean) {
            if (opcodeAndSource and Opcodes.SOURCE_MASK.inv() == Opcodes.INVOKESPECIAL && name == "<init>") seen++
            super.visitMethodInsn(opcodeAndSource, owner, name, descriptor, isInterface)
        }

        override fun onMethodEnter() {
            if (found == null && seen >= 0) found = calls[seen]
        }
    }
    ctor.accept(tracker)
    return found
}

private fun passThroughConstructor(parent: String, desc: String): MethodNode {
    val ctor = MethodNode(Opcodes.ACC_PUBLIC or Opcodes.ACC_SYNTHETIC, "<init>", desc, null, null)
    ctor.instructions.add(VarInsnNode(Opcodes.ALOAD, 0))
    var slot = 1
    for (arg in Type.getArgumentTypes(desc)) {
        ctor.instructions.add(VarInsnNode(arg.getOpcode(Opcodes.ILOAD), slot))
        slot += arg.size
    }
    ctor.instructions.add(MethodInsnNode(Opcodes.INVOKESPECIAL, parent, "<init>", desc, false))
    ctor.instructions.add(InsnNode(Opcodes.RETURN))
    return ctor
}
