//go:build !linux && !windows && !darwin

package mokusync

import (
	"context"
	"errors"
)

// Elsewhere the firewall is left to the user.
func (e *Engine) checkFirewall(context.Context, int) FirewallStatus { return FirewallStatus{} }

func (e *Engine) allowFirewall(context.Context, int) error {
	return errors.New("not supported on this system")
}
