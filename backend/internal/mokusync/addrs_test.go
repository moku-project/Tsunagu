package mokusync

import (
	"net"
	"reflect"
	"testing"
)

func addr(cidr, iface string, index int) localAddr {
	ip, n, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	return localAddr{ip: ip.To4(), mask: n.Mask, iface: iface, index: index}
}

func ips(as []localAddr) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.ip.String()
	}
	return out
}

// A typical Windows desktop: Wi-Fi plus Hyper-V, WSL, Docker, VirtualBox and Tailscale adapters, the virtual
// ones listed first the way Windows often orders them.
func windowsDesktop() []localAddr {
	return []localAddr{
		addr("172.20.0.1/20", "vEthernet (WSL)", 1),
		addr("172.17.0.1/16", "docker0", 2),
		addr("192.168.56.1/24", "VirtualBox Host-Only Network", 3),
		addr("100.87.200.59/32", "Tailscale", 4),
		addr("192.168.1.12/24", "Wi-Fi", 5),
		addr("203.0.113.7/24", "Ethernet 2", 6),
		addr("10.0.0.9/8", "Ethernet", 7),
	}
}

func TestAddressesRankTheRealLANFirst(t *testing.T) {
	got := ips(rankLocal(windowsDesktop(), net.ParseIP("192.168.1.12")))
	want := []string{"192.168.1.12", "10.0.0.9", "203.0.113.7", "100.87.200.59", "172.20.0.1", "172.17.0.1", "192.168.56.1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ranked %v, want %v", got, want)
	}
	// Without a default route, private addresses on physical interfaces still lead.
	if got := ips(rankLocal(windowsDesktop(), nil)); got[0] != "192.168.1.12" || got[1] != "10.0.0.9" {
		t.Fatalf("ranked without a default route: %v", got)
	}
}

func TestDefaultRouteWinsEvenOnAVirtualLookingInterface(t *testing.T) {
	// A Hyper-V external switch puts the real LAN on an interface named vEthernet.
	as := []localAddr{addr("172.20.0.1/20", "vEthernet (WSL)", 1), addr("192.168.1.30/24", "vEthernet (External Switch)", 2)}
	if got := ips(rankLocal(as, net.ParseIP("192.168.1.30"))); got[0] != "192.168.1.30" {
		t.Fatalf("ranked %v, want the default-route address first", got)
	}
	// A full-tunnel VPN carrying the default route still isn't what LAN peers can reach.
	as = []localAddr{addr("100.64.3.4/32", "tailscale0", 1), addr("192.168.1.30/24", "wlan0", 2)}
	if got := ips(rankLocal(as, net.ParseIP("100.64.3.4"))); got[0] != "192.168.1.30" {
		t.Fatalf("ranked %v, want the LAN address before the VPN", got)
	}
}

func TestOverlayAddressesAreKept(t *testing.T) {
	got := ips(rankLocal([]localAddr{addr("100.87.200.59/32", "tailscale0", 1)}, nil))
	if len(got) != 1 {
		t.Fatalf("a Tailscale-only device advertises %v; peers on the tailnet need it", got)
	}
}

func TestQueriesAreAnsweredOnTheQueriersSubnet(t *testing.T) {
	as := append(windowsDesktop(), addr("192.168.0.2/16", "Ethernet 3", 8))
	for src, want := range map[string]int{
		"192.168.1.40": 5, // Wi-Fi's /24 is more specific than Ethernet 3's /16
		"192.168.7.7":  8,
		"172.20.3.3":   1,
		"10.200.0.1":   7,
	} {
		got, ok := pickInterface(net.ParseIP(src), as)
		if !ok || got != want {
			t.Errorf("query from %s answered on interface %d (%v), want %d", src, got, ok, want)
		}
	}
	for _, src := range []string{"8.8.8.8", "fe80::1"} {
		if got, ok := pickInterface(net.ParseIP(src), as); ok {
			t.Errorf("query from %s matched interface %d, want none", src, got)
		}
	}
}

func TestPeerAddressesRankByWhatThisDeviceReaches(t *testing.T) {
	local := []localAddr{addr("192.168.1.12/24", "wlan0", 1), addr("172.17.0.1/16", "docker0", 2)}
	var in []net.IP
	for _, s := range []string{"100.80.1.1", "172.17.5.5", "203.0.113.9", "10.9.9.9", "192.168.1.50"} {
		in = append(in, net.ParseIP(s).To4())
	}
	var got []string
	for _, ip := range rankRemote(in, local) {
		got = append(got, ip.String())
	}
	want := []string{"192.168.1.50", "172.17.5.5", "10.9.9.9", "203.0.113.9", "100.80.1.1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ranked %v, want %v", got, want)
	}
}

func TestBrowseListsEveryAdvertisedAddressBestFirst(t *testing.T) {
	ad := newAdvert("0123456789abcdef", "PC", 6008)
	// What a Windows responder sent before it chose addresses by subnet: a VPN address ahead of the LAN one.
	reply := ad.answer(browseQuery(), [][4]byte{{100, 87, 200, 59}, {192, 168, 1, 20}}, true)
	s := newBrowseState()
	s.add(reply)
	s.add(reply) // heard on both browse sockets
	got := s.found("me")
	if len(got) != 1 || len(got[0].Addresses) != 2 {
		t.Fatalf("found %+v, want one device with both addresses once", got)
	}
	if got[0].Address != got[0].Addresses[0] || got[0].Addresses[1] != "http://100.87.200.59:6008" {
		t.Fatalf("found %+v, want the CGNAT address last", got[0])
	}
}
