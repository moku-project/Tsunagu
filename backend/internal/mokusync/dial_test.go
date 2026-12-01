package mokusync

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// closedAddress is an address where nothing listens, so connecting is refused at once.
func closedAddress(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

// silentAddress accepts connections but never answers, like a firewall that drops packets, without depending
// on how the test machine routes unroutable addresses.
func silentAddress(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL
}

func TestReachUsesTheFirstAddressThatAnswers(t *testing.T) {
	hub := newNode(t, "desktop", nil)
	good := serve(t, hub)
	addrs := []string{silentAddress(t), closedAddress(t), silentAddress(t), good.URL}
	start := time.Now()
	got, err := reach(context.Background(), good.Client(), addrs, hub.e.Node())
	if err != nil {
		t.Fatal(err)
	}
	if got != good.URL {
		t.Fatalf("reached %s, want %s", got, good.URL)
	}
	// Two silent addresses each hold their turn for one stagger; nothing waits out a timeout.
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %v; dead addresses were tried one after another", took)
	}
}

func TestReachSkipsAnotherDeviceAtAnAddress(t *testing.T) {
	hub := newNode(t, "desktop", nil)
	stranger := newNode(t, "stranger", nil)
	wrong, right := serve(t, stranger), serve(t, hub)
	got, err := reach(context.Background(), right.Client(), []string{wrong.URL, right.URL}, hub.e.Node())
	if err != nil || got != right.URL {
		t.Fatalf("reached %q, %v; want %s", got, err, right.URL)
	}
	if _, err := reach(context.Background(), right.Client(), []string{wrong.URL, closedAddress(t)}, hub.e.Node()); err == nil {
		t.Fatal("reached a device that isn't the one asked for")
	}
}

func TestReachWorksWithPeersThatPredateHello(t *testing.T) {
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(nodeHeader, "old-node")
		http.NotFound(w, r)
	}))
	defer old.Close()
	got, err := reach(context.Background(), old.Client(), []string{closedAddress(t), old.URL}, "old-node")
	if err != nil || got != old.URL {
		t.Fatalf("reached %q, %v; want the older peer", got, err)
	}
}

func TestReachExplainsWhenNothingAnswers(t *testing.T) {
	a, b := closedAddress(t), closedAddress(t)
	_, err := reach(context.Background(), nil, []string{a, b}, "")
	var ue *unreachableError
	if !errors.As(err, &ue) {
		t.Fatalf("error %v isn't explained", err)
	}
	for _, want := range []string{hostPort(a), hostPort(b), "same network", "firewall"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q doesn't mention %q", err, want)
		}
	}
}

func TestPairingWithSeveralAddressesSpendsTheCodeOnce(t *testing.T) {
	hub := newNode(t, "desktop", nil)
	srv := serve(t, hub)
	phone := newNode(t, "phone", nil)
	code, _, _ := hub.e.PairingCode(hub.ctx)
	preview, err := phone.e.PreviewAny(phone.ctx, srv.Client(), "", []string{closedAddress(t), srv.URL}, code)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Address != srv.URL || preview.Node != hub.e.Node() {
		t.Fatalf("preview %+v", preview)
	}
	if _, err := phone.e.ConnectAny(phone.ctx, srv.Client(), closedAddress(t)+", "+srv.URL, nil, code, preview.Node); err != nil {
		t.Fatal(err)
	}
	peers, _, err := phone.e.dialPeers(phone.ctx)
	if err != nil || len(peers) != 1 || peers[0].Address != srv.URL {
		t.Fatalf("stored peers %+v, %v; want the address that answered", peers, err)
	}
	if hub.e.pairFailures.Load() != 0 {
		t.Fatal("pairing counted a failed attempt, so the code went to more than one address")
	}
}

func TestDialErrorsSayWhatToCheck(t *testing.T) {
	const address = "http://192.168.1.20:6008"
	opErr := func(err error) error {
		return fmt.Errorf("Post %q: %w", address+previewPath, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", err)})
	}
	cases := []struct {
		name string
		err  error
		want []string
	}{
		{"refused", opErr(syscall.ECONNREFUSED), []string{"192.168.1.20:6008", "refused", "port 6008"}},
		{"timeout", fmt.Errorf("dial tcp: %w", context.DeadlineExceeded), []string{"no answer from 192.168.1.20:6008", "same network", "6008/TCP", "5353/UDP"}},
		{"windows timeout", errors.New("dial tcp 192.168.1.20:6008: connectex: A connection attempt failed because the connected party did not properly respond after a period of time"), []string{"no answer", "6008/TCP"}},
		{"windows refused", errors.New("dial tcp 192.168.1.20:6008: connectex: No connection could be made because the target machine actively refused it."), []string{"refused", "port 6008"}},
		{"no route", opErr(syscall.EHOSTUNREACH), []string{"no route", "192.168.1.20:6008"}},
		{"unknown host", &net.DNSError{Err: "no such host", Name: "desk.local"}, []string{"can't find 192.168.1.20:6008"}},
	}
	for _, c := range cases {
		err := explainDial(address, c.err)
		var ue *unreachableError
		if !errors.As(err, &ue) {
			t.Errorf("%s: %v wasn't explained", c.name, err)
			continue
		}
		if !errors.Is(err, c.err) {
			t.Errorf("%s: the cause was lost", c.name)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q doesn't mention %q", c.name, err, w)
			}
		}
		for _, raw := range []string{"dial tcp", "connectex", "Post "} {
			if strings.Contains(err.Error(), raw) {
				t.Errorf("%s: %q shows the raw error", c.name, err)
			}
		}
	}
	// Answers from the peer itself, like a wrong code, pass through untouched.
	peerErr := errors.New("403 Forbidden: pairing code is wrong or expired")
	if got := explainDial(address, peerErr); got != peerErr {
		t.Fatalf("a peer's answer became %v", got)
	}
}

func TestPreviewOfAClosedPortIsExplained(t *testing.T) {
	phone := newNode(t, "phone", nil)
	addr := closedAddress(t)
	_, err := phone.e.Preview(phone.ctx, nil, addr, "AAAAAAAA")
	if err == nil || !strings.Contains(err.Error(), hostPort(addr)+" refused") || strings.Contains(err.Error(), "dial tcp") {
		t.Fatalf("preview error %q", err)
	}
}
