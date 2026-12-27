// API adapted from QuickJS Android (https://github.com/cashapp/zipline), licensed under Apache License 2.0.
// See /NOTICE.md and /THIRD_PARTY_LICENSES/Apache-2.0.txt for full attribution.

package app.cash.quickjs

@Suppress("UNUSED_PARAMETER")
class QuickJsException @JvmOverloads constructor(detailMessage: String, jsStackTrace: String? = null) :
    RuntimeException(detailMessage)
