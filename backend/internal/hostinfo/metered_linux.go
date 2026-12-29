//go:build linux && !android

package hostinfo

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
)

// NetworkManager's NMMetered values.
const (
	nmMeteredYes      = 1
	nmMeteredNo       = 2
	nmMeteredGuessYes = 3
	nmMeteredGuessNo  = 4
)

// isMetered asks NetworkManager, which also flags Android tethering as metered; without it the answer is unknown.
func isMetered() (bool, bool) {
	conn, err := dbus.SystemBus()
	if err != nil {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var v dbus.Variant
	err = conn.Object("org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager").
		CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, "org.freedesktop.NetworkManager", "Metered").
		Store(&v)
	if err != nil {
		return false, false
	}
	switch m, _ := v.Value().(uint32); m {
	case nmMeteredYes, nmMeteredGuessYes:
		return true, true
	case nmMeteredNo, nmMeteredGuessNo:
		return false, true
	}
	return false, false
}
