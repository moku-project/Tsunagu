//go:build !linux && !windows

package mokusync

import (
	"context"
	"errors"
)

// macOS asks the user itself the first time an app listens.
func (e *Engine) checkFirewall(context.Context, int) FirewallStatus { return FirewallStatus{} }

func (e *Engine) allowFirewall(context.Context, int) error {
	return errors.New("not supported on this system")
}
