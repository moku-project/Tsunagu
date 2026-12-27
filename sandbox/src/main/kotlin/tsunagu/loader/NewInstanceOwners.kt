package tsunagu.loader

import com.googlecode.d2j.CallSite
import com.googlecode.d2j.DexLabel
import com.googlecode.d2j.Field
import com.googlecode.d2j.Method
import com.googlecode.d2j.Proto
import com.googlecode.d2j.reader.BaseDexFileReader
import com.googlecode.d2j.reader.Op
import com.googlecode.d2j.visitors.DexClassVisitor
import com.googlecode.d2j.visitors.DexCodeVisitor
import com.googlecode.d2j.visitors.DexFileVisitor
import com.googlecode.d2j.visitors.DexMethodVisitor

// R8 can leave `new T` calling a superclass's constructor; dex2jar would then lose T, so this keeps it.
internal class NewInstanceOwners(private val reader: BaseDexFileReader) : BaseDexFileReader by reader {
    override fun accept(dv: DexFileVisitor) = reader.accept(Files(dv))

    override fun accept(dv: DexFileVisitor, config: Int) = reader.accept(Files(dv), config)

    override fun accept(dv: DexFileVisitor, classIdx: Int, config: Int) = reader.accept(Files(dv), classIdx, config)

    private class Files(dv: DexFileVisitor) : DexFileVisitor(dv) {
        override fun visit(accessFlags: Int, className: String, superClass: String?, interfaceNames: Array<String>?): DexClassVisitor? =
            super.visit(accessFlags, className, superClass, interfaceNames)?.let(::Classes)
    }

    private class Classes(cv: DexClassVisitor) : DexClassVisitor(cv) {
        override fun visitMethod(accessFlags: Int, method: Method): DexMethodVisitor? =
            super.visitMethod(accessFlags, method)?.let(::Methods)
    }

    private class Methods(mv: DexMethodVisitor) : DexMethodVisitor(mv) {
        override fun visitCode(): DexCodeVisitor? = super.visitCode()?.let(::Code)
    }

    // A register holds what new-instance made until anything else names it or control can arrive from elsewhere.
    private class Code(cv: DexCodeVisitor) : DexCodeVisitor(cv) {
        private val created = HashMap<Int, String>()

        private fun forget(vararg regs: Int) = regs.forEach(created::remove)

        override fun visitTypeStmt(op: Op, a: Int, b: Int, type: String) {
            forget(a, b)
            if (op == Op.NEW_INSTANCE) created[a] = type
            super.visitTypeStmt(op, a, b, type)
        }

        override fun visitMethodStmt(op: Op, args: IntArray, method: Method) {
            val type = args.firstOrNull()?.let(created::get)
            val direct = op == Op.INVOKE_DIRECT || op == Op.INVOKE_DIRECT_RANGE
            val call = if (direct && method.name == "<init>" && type != null && type != method.owner) {
                Method(type, method.name, method.proto)
            } else {
                method
            }
            forget(*args)
            super.visitMethodStmt(op, args, call)
        }

        override fun visitLabel(label: DexLabel) {
            created.clear()
            super.visitLabel(label)
        }

        override fun visitStmt2R1N(op: Op, distReg: Int, srcReg: Int, content: Int) {
            forget(distReg, srcReg)
            super.visitStmt2R1N(op, distReg, srcReg, content)
        }

        override fun visitStmt3R(op: Op, a: Int, b: Int, c: Int) {
            forget(a, b, c)
            super.visitStmt3R(op, a, b, c)
        }

        override fun visitConstStmt(op: Op, ra: Int, value: Any?) {
            forget(ra)
            super.visitConstStmt(op, ra, value)
        }

        override fun visitFillArrayDataStmt(op: Op, ra: Int, array: Any?) {
            forget(ra)
            super.visitFillArrayDataStmt(op, ra, array)
        }

        override fun visitFieldStmt(op: Op, a: Int, b: Int, field: Field) {
            forget(a, b)
            super.visitFieldStmt(op, a, b, field)
        }

        override fun visitFilledNewArrayStmt(op: Op, args: IntArray, type: String) {
            forget(*args)
            super.visitFilledNewArrayStmt(op, args, type)
        }

        override fun visitJumpStmt(op: Op, a: Int, b: Int, label: DexLabel) {
            forget(a, b)
            super.visitJumpStmt(op, a, b, label)
        }

        override fun visitSparseSwitchStmt(op: Op, ra: Int, cases: IntArray, labels: Array<DexLabel>) {
            forget(ra)
            super.visitSparseSwitchStmt(op, ra, cases, labels)
        }

        override fun visitPackedSwitchStmt(op: Op, aA: Int, firstCase: Int, labels: Array<DexLabel>) {
            forget(aA)
            super.visitPackedSwitchStmt(op, aA, firstCase, labels)
        }

        override fun visitStmt2R(op: Op, a: Int, b: Int) {
            forget(a, b)
            super.visitStmt2R(op, a, b)
        }

        override fun visitStmt1R(op: Op, reg: Int) {
            forget(reg)
            super.visitStmt1R(op, reg)
        }

        override fun visitMethodStmt(op: Op, args: IntArray, callSite: CallSite) {
            forget(*args)
            super.visitMethodStmt(op, args, callSite)
        }

        override fun visitMethodStmt(op: Op, args: IntArray, bsm: Method, proto: Proto) {
            forget(*args)
            super.visitMethodStmt(op, args, bsm, proto)
        }
    }
}
