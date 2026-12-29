// Package hostinfo reads facts about the machine the server runs on.
package hostinfo

// Metered reports whether the connection is metered, like a hotspot or capped plan, and whether that is known.
func Metered() (metered, known bool) { return isMetered() }
