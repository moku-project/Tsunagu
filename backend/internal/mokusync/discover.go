package mokusync

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

const browseWait = 1500 * time.Millisecond

type NearbyDevice struct {
	Nearby
	Paired bool `json:"paired"`
}

// find runs discovery and makes every result carry its address list, which an app's own browser may leave out.
func (e *Engine) find(ctx context.Context) ([]Nearby, error) {
	found, err := e.discover(ctx, e.node)
	if err != nil {
		return nil, err
	}
	for i, n := range found {
		if len(n.Addresses) == 0 {
			found[i].Addresses = []string{n.Address}
		} else if n.Address == "" {
			found[i].Address = n.Addresses[0]
		}
	}
	return found, nil
}

func (e *Engine) Nearby(ctx context.Context) ([]NearbyDevice, error) {
	if e.discover == nil {
		return nil, errors.New("local network discovery is off on this device")
	}
	found, err := e.find(ctx)
	if err != nil {
		return nil, err
	}
	paired := map[string]bool{}
	rows, err := e.db.QueryContext(ctx, `SELECT node FROM sync_peers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var node string
		if err := rows.Scan(&node); err != nil {
			return nil, err
		}
		paired[node] = true
	}
	out := make([]NearbyDevice, 0, len(found))
	for _, n := range found {
		out = append(out, NearbyDevice{Nearby: n, Paired: paired[n.Node]})
	}
	return out, rows.Err()
}

// rediscover moves dialed peers to the address they now advertise, for when DHCP gave them a new one. A peer
// advertising several addresses moves to the first that answers as that peer.
func (e *Engine) rediscover(ctx context.Context) (int, error) {
	if e.discover == nil {
		return 0, nil
	}
	found, err := e.find(ctx)
	if err != nil {
		return 0, err
	}
	moved := 0
	for _, n := range found {
		var old string
		err := e.db.QueryRowContext(ctx, `SELECT address FROM sync_peers WHERE node = ? AND dial_token != ''`, n.Node).Scan(&old)
		if err != nil || !replaceable(old) {
			continue
		}
		address := n.Address
		if len(n.Addresses) > 1 {
			if address, err = reach(ctx, nil, n.Addresses, n.Node); err != nil {
				continue
			}
		}
		if address == old {
			continue
		}
		if _, err := e.db.ExecContext(ctx, `UPDATE sync_peers SET address = ? WHERE node = ?`, address, n.Node); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, nil
}

// replaceable keeps addresses the user chose on purpose, like a hostname or HTTPS proxy, untouched.
func replaceable(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	return net.ParseIP(host) != nil || strings.HasSuffix(strings.ToLower(host), ".local")
}

// Addresses lists where other devices can reach this instance's sync port, the likeliest first: the address the
// default route uses, then other LAN ones, then VPN and overlay ones like Tailscale, then virtual adapters.
func (e *Engine) Addresses() []string {
	port := e.syncPort.Load()
	if port == 0 {
		return []string{}
	}
	out := []string{}
	for _, ip := range interfaceIPv4s(nil) {
		out = append(out, fmt.Sprintf("http://%s", net.JoinHostPort(net.IP(ip[:]).String(), fmt.Sprint(port))))
	}
	return out
}

// BrowseLAN is the discovery Tsunagu uses outside tests.
func BrowseLAN(ctx context.Context, self string) ([]Nearby, error) {
	return Browse(ctx, browseWait, self)
}
