package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/mokusync"
	"tsunagu/backend/internal/sandbox"
	"tsunagu/backend/internal/sync"
)

// syncResolver fetches a synced library title through the same path as opening it in the app.
type syncResolver struct {
	sy *sync.Syncer
	sc *sandbox.SupervisedClient
}

func (r syncResolver) Resolve(ctx context.Context, packageName, externalID string) error {
	c, err := r.sc.Ensure(ctx)
	if err != nil {
		return err
	}
	_, err = r.sy.ResolveMedia(ctx, c, packageName, externalID, true)
	return err
}

func (s *Server) listenForPeers(ctx context.Context, e *mokusync.Engine, addr string, advertise bool) error {
	if !strings.Contains(addr, ":") {
		addr = ":" + addr
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		host, want, _ := net.SplitHostPort(addr)
		var fallbackErr error
		// Last start's fallback comes first, so paired devices find this one where they left it.
		if last := e.FallbackPort(ctx); last != 0 {
			ln, fallbackErr = net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(last)))
		}
		if ln == nil {
			ln, fallbackErr = net.Listen("tcp", net.JoinHostPort(host, "0"))
		}
		if fallbackErr != nil {
			e.SetListenProblem(fmt.Sprintf("Other devices can't pair with or sync to this one: port %s is unavailable (%v).", want, err))
			return fallbackErr
		}
		got := ln.Addr().(*net.TCPAddr).Port
		if err := e.SetFallbackPort(ctx, got); err != nil {
			log.Printf("moku-sync: remember port %d: %v", got, err)
		}
		log.Printf("moku-sync: %s unavailable (%v), listening on %s instead; firewall rules and addresses for port %s won't reach it", addr, err, ln.Addr(), want)
		// A port that changes every start defeats firewall rules and typed addresses, so the apps say so.
		e.SetListenProblem(fmt.Sprintf("Port %s is in use by another program, so this device listens on port %d until Moku restarts "+
			"with %s free. Firewall rules and addresses that name port %s won't reach it.", want, got, want, want))
	}
	srv := &http.Server{
		Handler:           &mokusync.Handler{E: e, PeerOnly: true},
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	// Closing the listener too frees the port on return, even before Serve has started.
	s.cleanups = append(s.cleanups, func() { _ = srv.Close(); _ = ln.Close() })
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("moku-sync: peer listener: %v", err)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	e.SetSyncPort(port)
	log.Printf("moku-sync: other devices pair and sync on port %d", port)
	if !advertise {
		return nil
	}
	go func() {
		if err := e.Advertise(ctx, port); err != nil {
			log.Printf("moku-sync: not advertised on the local network: %v", err)
		}
	}()
	return nil
}
