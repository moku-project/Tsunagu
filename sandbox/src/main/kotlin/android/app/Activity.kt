package android.app

import android.content.ContextWrapper

// Sources declare deep-link activities; headless, nothing ever starts one.
open class Activity : ContextWrapper(null)
