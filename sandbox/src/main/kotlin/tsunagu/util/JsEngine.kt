package tsunagu.util

import org.graalvm.polyglot.Engine

// One engine for every JS context, so scripts and their compiled code are shared.
object JsEngine {
    val engine: Engine by lazy { Engine.newBuilder("js", "regex").build() }
}
