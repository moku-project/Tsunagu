// Package hostinfo reads facts about the machine the server runs on.
package hostinfo

// Metered reports whether the system counts the active connection as metered, such as a phone hotspot
// or a capped plan, and whether it could tell at all.
func Metered() (metered, known bool) { return isMetered() }
