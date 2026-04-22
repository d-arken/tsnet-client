// Command tsnet-client is a minimal TCP forwarder built on Tailscale's tsnet
// library. It joins a tailnet (Tailscale SaaS or a self-hosted Headscale
// control server) and proxies a local TCP port to a single upstream address
// reachable over the tailnet.
//
// It is intended for platforms that disallow NET_ADMIN / TUN (Railway,
// Render, Fly without elevated caps, etc.) where a standard tailscaled
// container cannot run.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"tailscale.com/tsnet"
)

const defaultListenAddr = "[::]:5432"

type config struct {
	AuthKey    string
	Target     string
	ListenAddr string
	Hostname   string
	ControlURL string
	StateDir   string
	Ephemeral  bool
	DialTimeout time.Duration
}

func loadConfig() (*config, error) {
	cfg := &config{
		AuthKey:     os.Getenv("TS_AUTHKEY"),
		Target:      os.Getenv("TS_TARGET"),
		ListenAddr:  envOr("LISTEN_ADDR", defaultListenAddr),
		Hostname:    envOr("TS_HOSTNAME", "tsnet-client"),
		ControlURL:  os.Getenv("TS_CONTROL_URL"),
		StateDir:    os.Getenv("TS_STATE_DIR"),
		Ephemeral:   envBool("TS_EPHEMERAL", true),
		DialTimeout: envDuration("DIAL_TIMEOUT", 30*time.Second),
	}

	// Railway convention: PORT overrides the listen port but keeps [::] bind.
	if p := os.Getenv("PORT"); p != "" {
		if _, err := strconv.Atoi(p); err != nil {
			return nil, fmt.Errorf("invalid PORT %q: %w", p, err)
		}
		cfg.ListenAddr = "[::]:" + p
	}

	if cfg.AuthKey == "" {
		return nil, errors.New("TS_AUTHKEY is required")
	}
	if cfg.Target == "" {
		return nil, errors.New("TS_TARGET is required (e.g. \"db.internal:5432\")")
	}
	if _, _, err := net.SplitHostPort(cfg.Target); err != nil {
		return nil, fmt.Errorf("TS_TARGET must be host:port: %w", err)
	}
	return cfg, nil
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	s := &tsnet.Server{
		Hostname:  cfg.Hostname,
		AuthKey:   cfg.AuthKey,
		Ephemeral: cfg.Ephemeral,
	}
	if cfg.ControlURL != "" {
		s.ControlURL = cfg.ControlURL
	}
	if cfg.StateDir != "" {
		s.Dir = cfg.StateDir
	}
	defer s.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	upCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if _, err := s.Up(upCtx); err != nil {
		log.Fatalf("tsnet up: %v", err)
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		log.Fatalf("listen %s: %v", cfg.ListenAddr, err)
	}
	defer ln.Close()

	log.Printf("tsnet-client ready: hostname=%q listen=%s target=%s ephemeral=%t",
		cfg.Hostname, cfg.ListenAddr, cfg.Target, cfg.Ephemeral)

	go func() {
		<-ctx.Done()
		log.Printf("shutdown: closing listener")
		_ = ln.Close()
	}()

	var wg sync.WaitGroup
	for {
		client, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				break
			}
			log.Printf("accept: %v", err)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			handleConn(ctx, s, client, cfg.Target, cfg.DialTimeout)
		}()
	}

	log.Printf("shutdown: waiting for in-flight connections")
	wg.Wait()
	log.Printf("shutdown: done")
}

// closeWriter is implemented by both *net.TCPConn and tsnet's connections;
// we use it to propagate half-close so TLS and long-running queries don't
// stall after the client finishes sending.
type closeWriter interface {
	CloseWrite() error
}

func handleConn(parent context.Context, s *tsnet.Server, client net.Conn, target string, dialTimeout time.Duration) {
	defer client.Close()

	dialCtx, cancel := context.WithTimeout(parent, dialTimeout)
	upstream, err := s.Dial(dialCtx, "tcp", target)
	cancel()
	if err != nil {
		log.Printf("dial %s: %v", target, err)
		return
	}
	defer upstream.Close()

	errc := make(chan error, 2)
	go pipe(upstream, client, errc)
	go pipe(client, upstream, errc)

	// Wait for the first direction to finish, then let the other drain
	// before tearing the pair down. This avoids truncating a long server
	// response (e.g. a big SELECT result) when the client half-closes.
	<-errc
	<-errc
}

func pipe(dst, src net.Conn, errc chan<- error) {
	_, err := io.Copy(dst, src)
	if cw, ok := dst.(closeWriter); ok {
		_ = cw.CloseWrite()
	}
	errc <- err
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.ToLower(os.Getenv(key))
	switch v {
	case "":
		return fallback
	case "1", "t", "true", "yes", "on":
		return true
	case "0", "f", "false", "no", "off":
		return false
	default:
		log.Printf("warning: %s=%q not recognized, using default %t", key, v, fallback)
		return fallback
	}
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Printf("warning: %s=%q invalid duration, using default %s", key, v, fallback)
		return fallback
	}
	return d
}
