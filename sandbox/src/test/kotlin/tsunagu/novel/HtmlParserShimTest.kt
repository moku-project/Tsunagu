package tsunagu.novel

import org.graalvm.polyglot.Context
import org.graalvm.polyglot.HostAccess
import kotlin.test.Test
import kotlin.test.assertEquals

class HtmlParserShimTest {

    private fun eval(script: String): String {
        val c = Context.newBuilder("js", "regex")
            .allowHostAccess(HostAccess.ALL)
            .allowHostClassLookup { false }
            .build()
        c.use {
            val bindings = c.getBindings("js")
            bindings.putMember("__hostRequire", NovelJsBridge.requireFn("test", c.eval("js", "(function(v){return Promise.resolve(v);})")))
            c.eval("js", NovelJsBridge.REQUIRE_GLUE)
            return c.eval("js", script).asString()
        }
    }

    @Test
    fun pauseStopsCallbacks() {
        val result = eval(
            """
            var seen = [];
            var p = new (__require('htmlparser2').Parser)({
                ontext: function (t) { seen.push(t); },
                onclosetag: function (name) { if (name === 'div') p.pause(); },
                onend: function () { seen.push('end'); },
            });
            p.write('<div>kept</div><p>dropped</p>');
            p.end();
            seen.join('|');
            """,
        )
        assertEquals("kept", result)
    }
}
