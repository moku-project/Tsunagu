package android.widget

import android.content.Context
import android.util.Log

/** Sources toast after a settings change; headless, the text goes to the log. */
class Toast private constructor(private val text: CharSequence?) {
    fun show() {
        Log.i("Toast", text?.toString().orEmpty())
    }

    companion object {
        const val LENGTH_SHORT = 0
        const val LENGTH_LONG = 1

        @JvmStatic
        @Suppress("UNUSED_PARAMETER")
        fun makeText(context: Context?, text: CharSequence?, duration: Int): Toast = Toast(text)

        @JvmStatic
        @Suppress("UNUSED_PARAMETER")
        fun makeText(context: Context?, resId: Int, duration: Int): Toast = Toast(context?.getString(resId))
    }
}
