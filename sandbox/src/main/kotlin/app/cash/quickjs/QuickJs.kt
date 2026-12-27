// API adapted from QuickJS Android (https://github.com/cashapp/zipline), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package app.cash.quickjs

import org.graalvm.polyglot.Context
import org.graalvm.polyglot.PolyglotException
import org.graalvm.polyglot.Source
import org.graalvm.polyglot.Value
import tsunagu.util.JsEngine
import java.io.Closeable

/** The QuickJs the apps hand extensions, run on GraalJS with no host access, as QuickJS has none. */
class QuickJs private constructor(private val context: Context) : Closeable {

    fun evaluate(script: String, fileName: String): Any? = try {
        context.eval(Source.newBuilder("js", script, fileName).buildLiteral()).toJava()
    } catch (e: PolyglotException) {
        if (!e.isGuestException) throw e
        throw QuickJsException(e.message ?: "JavaScript error").apply { initCause(e) }
    }

    fun evaluate(script: String): Any? = evaluate(script, "?")

    override fun close() = context.close()

    companion object {
        @JvmStatic
        fun create(): QuickJs = QuickJs(Context.newBuilder("js").engine(JsEngine.engine).build())
    }
}

// QuickJs returns strings, booleans, Integer or Double numbers and Object[] arrays; anything else is null.
private fun Value.toJava(): Any? = when {
    isNull -> null
    isBoolean -> asBoolean()
    isString -> asString()
    isNumber -> if (fitsInInt()) asInt() else asDouble()
    hasArrayElements() -> Array(arraySize.toInt()) { getArrayElement(it.toLong()).toJava() }
    else -> null
}
