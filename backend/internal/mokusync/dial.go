package mokusync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

const helloPath = PeerPrefix + "hello"

var dialStagger = 250 * time.Millisecond

// probeTimeout bounds one probe; defaultClient's dial timeout ends unanswered connects sooner.
const probeTimeout = 8 * time.Second

func peerAddresses(address string, extra []string) ([]string, error) {
	raw := strings.FieldsFunc(address, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
	raw = append(raw, extra...)
	var out []string
	var first error
	seen := map[string]bool{}
	for _, r := range raw {
		a, err := peerAddress(r)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		if first == nil {
			first = errors.New("missing address")
		}
		return nil, first
	}
	return out, nil
}

// probe asks the sync listener at address who it is.
func probe(ctx context.Context, client *http.Client, address string) (string, error) {
	if client == nil {
		client = defaultClient
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+helloPath, nil)
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", explainDial(address, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	node := res.Header.Get(nodeHeader)
	if node == "" {
		return "", fmt.Errorf("%s answers, but it isn't a Moku device's sync port (%s)", hostPort(address), res.Status)
	}
	return node, nil
}

func reach(ctx context.Context, client *http.Client, addresses []string, node string) (string, error) {
	if len(addresses) == 1 {
		return addresses[0], nil
	}
	if len(addresses) == 0 {
		return "", errors.New("missing address")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		i   int
		err error
	}
	results := make(chan result, len(addresses))
	errs := make([]error, len(addresses))
	start := func(i int) {
		go func() {
			got, err := probe(ctx, client, addresses[i])
			if err == nil && node != "" && got != node {
				err = fmt.Errorf("%s: %w", hostPort(addresses[i]), errWrongDevice)
			}
			results <- result{i, err}
		}()
	}
	next, pending := 0, 0
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			if next < len(addresses) {
				start(next)
				next++
				pending++
				timer.Reset(dialStagger)
			}
		case r := <-results:
			pending--
			if r.err == nil {
				return addresses[r.i], nil
			}
			errs[r.i] = r.err
			// A failure frees its turn: start the next address now instead of waiting out the stagger.
			if next < len(addresses) {
				timer.Reset(0)
			} else if pending == 0 {
				return "", unreachableAll(addresses, errs)
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// unreachableError explains a failed connection in terms of what to check, keeping the cause for errors.Is.
type unreachableError struct {
	msg string
	err error
}

func (e *unreachableError) Error() string { return e.msg }
func (e *unreachableError) Unwrap() error { return e.err }

func unreachableAll(addresses []string, errs []error) error {
	var wrong, other error
	for _, err := range errs {
		switch {
		case errors.Is(err, errWrongDevice):
			wrong = err
		case !errors.As(err, new(*unreachableError)) && other == nil:
			other = err
		}
	}
	// A specific answer beats a list of timeouts: it says something actually answered.
	if other != nil {
		return other
	}
	if wrong != nil {
		return errors.New("a different device answers at every address that responded")
	}
	hosts := make([]string, len(addresses))
	for i, a := range addresses {
		hosts[i] = hostPort(a)
	}
	return &unreachableError{
		msg: fmt.Sprintf("couldn't reach the device at %s. Check both devices are on the same network, that Moku is open "+
			"on the other one, and that its firewall allows port %s/TCP (and 5353/UDP for finding devices nearby)",
			strings.Join(hosts, ", "), portOf(addresses[0])),
		err: errors.Join(errs...),
	}
}

func explainDial(address string, err error) error {
	if err == nil || errors.As(err, new(*unreachableError)) || errors.Is(err, context.Canceled) {
		return err
	}
	hp, port := hostPort(address), portOf(address)
	msg := ""
	text := strings.ToLower(err.Error())
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr):
		msg = fmt.Sprintf("can't find %s on the network. Check the name, or use the device's IP address", hp)
	case errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(text, "refused"):
		msg = fmt.Sprintf("%s refused the connection: nothing accepts sync on port %s there. Check Moku is open on "+
			"that device and that it shows port %s in its sync settings", hp, port, port)
	case errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) || strings.Contains(text, "unreachable") ||
		strings.Contains(text, "no route to host"):
		msg = fmt.Sprintf("there's no route from this device to %s. Check both devices are on the same network", hp)
	case isTimeout(err, text):
		msg = fmt.Sprintf("no answer from %s. Check both devices are on the same network, that Moku is open on the other "+
			"one, and that its firewall allows port %s/TCP (and 5353/UDP for finding devices nearby)", hp, port)
	default:
		return err
	}
	return &unreachableError{msg: msg, err: err}
}

func isTimeout(err error, text string) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		(errors.As(err, &ne) && ne.Timeout()) || errors.Is(err, syscall.ETIMEDOUT) ||
		// Windows' WSAETIMEDOUT isn't syscall.ETIMEDOUT.
		strings.Contains(text, "timed out") || strings.Contains(text, "did not properly respond")
}

// hostPort is the host:port part of an address or URL, for messages.
func hostPort(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return address
}

// portOf is the port an address dials, for telling people which one to open.
func portOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return DefaultSyncPort
	}
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}
