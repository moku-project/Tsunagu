//go:build !windows && !(linux && !android)

package hostinfo

func isMetered() (bool, bool) { return false, false }
