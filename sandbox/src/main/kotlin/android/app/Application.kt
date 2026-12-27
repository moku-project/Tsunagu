package android.app

import android.content.ContextWrapper
import android.content.FileBackedSharedPreferences
import android.content.SharedPreferences
import android.os.Bundle
import java.io.File
import java.util.concurrent.ConcurrentHashMap

class Application : ContextWrapper(null) {
    private val prefs = ConcurrentHashMap<String, SharedPreferences>()

    override fun getSharedPreferences(name: String, mode: Int): SharedPreferences =
        prefs.getOrPut(name) {
            val safe = name.replace(Regex("[^A-Za-z0-9._-]"), "_")
            FileBackedSharedPreferences(File(prefsRoot, "$safe.json"))
        }

    // No activity ever runs here, so there is nothing to report to the callbacks.
    fun registerActivityLifecycleCallbacks(callback: ActivityLifecycleCallbacks) = Unit

    fun unregisterActivityLifecycleCallbacks(callback: ActivityLifecycleCallbacks) = Unit

    interface ActivityLifecycleCallbacks {
        fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?)

        fun onActivityStarted(activity: Activity)

        fun onActivityResumed(activity: Activity)

        fun onActivityPaused(activity: Activity)

        fun onActivityStopped(activity: Activity)

        fun onActivitySaveInstanceState(activity: Activity, outState: Bundle)

        fun onActivityDestroyed(activity: Activity)
    }

    companion object {
        @JvmStatic
        var prefsRoot: File = File("shared-prefs")
    }
}
