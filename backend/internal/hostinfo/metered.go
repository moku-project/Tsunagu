// Package hostinfo reads facts about the machine the server runs on.
package hostinfo

// Metered reports whether the connection is metered, and whether that's known.
func Metered() (metered, known bool) { return isMetered() }
