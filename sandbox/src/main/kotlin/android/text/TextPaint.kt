package android.text

import android.graphics.Paint

open class TextPaint : Paint {
    @JvmField var linkColor: Int = 0xFF33B5E5.toInt()

    constructor() : super()

    constructor(flags: Int) : super(flags)

    constructor(p: Paint) : super(p) {
        if (p is TextPaint) linkColor = p.linkColor
    }
}
