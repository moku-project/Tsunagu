package dalvik.system

open class BaseDexClassLoader(dexPath: String?, optimizedDirectory: String?, librarySearchPath: String?, parent: ClassLoader?) :
    ClassLoader(parent) {
    init {
        throw UnsupportedOperationException("Loading dex code at runtime isn't supported: $dexPath")
    }
}

open class DexClassLoader(dexPath: String?, optimizedDirectory: String?, librarySearchPath: String?, parent: ClassLoader?) :
    BaseDexClassLoader(dexPath, optimizedDirectory, librarySearchPath, parent)
