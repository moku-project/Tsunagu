package mokusync

import (
	"net"
	"sort"
	"strings"
)

// localAddr is one IPv4 address of this machine, with what ranking and interface matching need to know.
type localAddr struct {
	ip    net.IP
	mask  net.IPMask
	iface string
	index int
}

func (a localAddr) contains(ip net.IP) bool {
	return (&net.IPNet{IP: a.ip.Mask(a.mask), Mask: a.mask}).Contains(ip)
}

// tier orders addresses by how likely another device on the LAN can reach them; lower is better.
type tier int

const (
	tierDefaultRoute tier = iota // the address the default route leaves from: the real LAN on almost every machine
	tierLAN                      // a private address on an interface that looks physical
	tierOther                    // a public address on an interface that looks physical
	tierOverlay                  // Tailscale, ZeroTier, WireGuard and other VPNs: reachable only by peers on the same overlay
	tierVirtual                  // Hyper-V, WSL, Docker, VirtualBox and similar: reachable only from this machine's VMs
)

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}

// Interface names, lowercased. Windows uses friendly names like "vEthernet (WSL)", others short ones like "docker0".
var (
	overlayPrefixes = []string{"tailscale", "zt", "utun", "wg", "tun", "ipsec", "ppp", "nordlynx"}
	overlayWords    = []string{"tailscale", "zerotier", "wireguard", "vpn", "tap-windows", "wintun"}
	virtualPrefixes = []string{"docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "lxc", "lxd", "cni", "flannel", "cali", "podman", "tap", "vnet", "bridge"}
	virtualWords    = []string{"vethernet", "hyper-v", "virtualbox", "vmware", "wsl", "host-only", "default switch", "npcap", "loopback", "bluetooth"}
)

func nameHas(name string, prefixes, words []string) bool {
	name = strings.ToLower(name)
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	for _, w := range words {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

func isOverlay(ip net.IP, iface string) bool {
	return cgnat.Contains(ip) || nameHas(iface, overlayPrefixes, overlayWords)
}

// classify ranks one local address. defaultIP is the address the default route uses, or nil when unknown; it wins
// even on a virtual-looking interface, since a Hyper-V external switch named "vEthernet (…)" can be the real LAN.
func classify(ip net.IP, iface string, defaultIP net.IP) tier {
	overlay := isOverlay(ip, iface)
	switch {
	case defaultIP != nil && ip.Equal(defaultIP) && !overlay:
		return tierDefaultRoute
	case overlay:
		return tierOverlay
	case nameHas(iface, virtualPrefixes, virtualWords):
		return tierVirtual
	case ip.IsPrivate():
		return tierLAN
	default:
		return tierOther
	}
}

// rankLocal sorts addresses best first, keeping the system's order within a tier. Nothing is dropped: an overlay
// address is how peers reach this device over Tailscale, and a virtual one may still be someone's only route.
func rankLocal(addrs []localAddr, defaultIP net.IP) []localAddr {
	out := append([]localAddr(nil), addrs...)
	sort.SliceStable(out, func(i, j int) bool {
		return classify(out[i].ip, out[i].iface, defaultIP) < classify(out[j].ip, out[j].iface, defaultIP)
	})
	return out
}

// pickInterface is the interface whose subnet holds src, preferring the most specific subnet, for answering a
// query on the network it came from when the OS doesn't say which interface received it (Windows).
func pickInterface(src net.IP, addrs []localAddr) (index int, ok bool) {
	src = src.To4()
	if src == nil {
		return 0, false
	}
	best := -1
	for _, a := range addrs {
		if !a.contains(src) {
			continue
		}
		if ones, _ := a.mask.Size(); ones > best {
			best, index, ok = ones, a.index, true
		}
	}
	return index, ok
}

// rankRemote orders a peer's advertised addresses by how likely this device reaches them: first ones on a subnet
// this device is on (physical interfaces before virtual), then other private ones, then public, then CGNAT.
func rankRemote(ips []net.IP, local []localAddr) []net.IP {
	score := func(ip net.IP) int {
		onVirtual := false
		for _, a := range local {
			if a.contains(ip) {
				if !isOverlay(a.ip, a.iface) && !nameHas(a.iface, virtualPrefixes, virtualWords) {
					return 0
				}
				onVirtual = true
			}
		}
		switch {
		case onVirtual:
			return 1
		case cgnat.Contains(ip):
			return 4
		case ip.IsPrivate():
			return 2
		default:
			return 3
		}
	}
	out := append([]net.IP(nil), ips...)
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) < score(out[j]) })
	return out
}

// localAddrs lists this machine's usable IPv4 addresses, on ifi alone when it's set.
func localAddrs(ifi *net.Interface) []localAddr {
	var ifaces []net.Interface
	if ifi != nil {
		ifaces = []net.Interface{*ifi}
	} else if all, err := net.Interfaces(); err == nil {
		ifaces = all
	}
	var out []localAddr
	for _, it := range ifaces {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := it.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.IsLoopback() || n.IP.IsLinkLocalUnicast() {
				continue
			}
			v4 := n.IP.To4()
			if v4 == nil {
				continue
			}
			mask := n.Mask
			if len(mask) == net.IPv6len {
				mask = mask[12:]
			}
			out = append(out, localAddr{ip: v4, mask: mask, iface: it.Name, index: it.Index})
		}
	}
	return out
}

// defaultRouteIP is the source address the OS picks for the default route, or nil without one. Connecting a UDP
// socket only looks the route up; nothing is sent, and 192.0.2.1 is a documentation address nobody owns.
func defaultRouteIP() net.IP {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return nil
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok {
		return a.IP.To4()
	}
	return nil
}

// rankedLocal is localAddrs best first.
func rankedLocal(ifi *net.Interface) []localAddr {
	return rankLocal(localAddrs(ifi), defaultRouteIP())
}
