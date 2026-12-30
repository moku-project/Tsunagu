package mokusync

import (
	"context"
	"errors"
	"sync"
	"time"
)

// FirewallStatus says whether the firewall blocks incoming sync connections.
type FirewallStatus struct {
	Blocked bool `json:"blocked"`
	// CanAllow means AllowFirewall can open it after an admin prompt.
	CanAllow bool `json:"canAllow,omitempty"`
	// NixOS firewalls are set in system config, so the fix is a config line.
	NixOS bool `json:"nixos,omitempty"`
}

const mdnsPort = 5353

var ErrFirewallCancelled = errors.New("cancelled")

// Checking runs system tools, so the answer is cached for a minute.
type firewallCache struct {
	mu       sync.Mutex
	status   FirewallStatus
	port     int
	checked  time.Time
	checking bool
}

func (e *Engine) Firewall() FirewallStatus {
	port := e.SyncPort()
	if port == 0 {
		return FirewallStatus{}
	}
	c := &e.firewall
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.checking && (c.port != port || time.Since(c.checked) > time.Minute) {
		c.checking = true
		go func() { e.storeFirewall(port, e.checkFirewall(context.Background(), port)) }()
	}
	if c.port != port {
		return FirewallStatus{}
	}
	return c.status
}

func (e *Engine) storeFirewall(port int, st FirewallStatus) {
	c := &e.firewall
	c.mu.Lock()
	c.status, c.port, c.checked, c.checking = st, port, time.Now(), false
	c.mu.Unlock()
}

// AllowFirewall opens the sync port after an admin prompt.
func (e *Engine) AllowFirewall(ctx context.Context) error {
	port := e.SyncPort()
	if port == 0 {
		return errors.New("this device isn't listening for other devices")
	}
	if err := e.allowFirewall(ctx, port); err != nil {
		return err
	}
	e.firewall.mu.Lock()
	e.firewall.checking = true
	e.firewall.mu.Unlock()
	e.storeFirewall(port, e.checkFirewall(ctx, port))
	return nil
}
