// Command repl is the sandbox bridge — see bridge.go for the contract.
package main

import (
	"context"
	//nolint:gosec // cache identity only, per Redis EVALSHA semantics
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/elcuervo/emb/internal/config"
)

// run is the process body: it parses argv, builds the bridge, and serves until
// the process is signaled. Errors are returned so main_entry.go is the only
// place that exits.
func run(args []string) error {
	fs := flag.NewFlagSet("repl", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "HTTP listen address for the bridge")
	upstream := fs.String("upstream", "127.0.0.1:6379", "emb server address (loopback only)")
	configPath := fs.String("config", "", "emb server config, read for the preloaded preset digests")
	origins := fs.String("origins", "", "comma-separated CORS origin allowlist")
	trustProxy := fs.Bool("trust-proxy", false, "key the per-client rate limit on X-Forwarded-For (only when a trusted proxy sets it)")
	timeout := fs.Duration("timeout", 0, "per-command upstream deadline (0 = default)")
	embTop := fs.String("emb-top", "emb-top", "path to the emb-top binary that feeds the live dashboard")
	sidekick := fs.String("sidekick", "", "sidekick monitor origin to serve under /sidekick/ (empty = off)")
	statsEvery := fs.Duration("stats-interval", statsInterval, "poll interval for the live dashboard")
	statsWindowPolls := fs.Int("stats-window", statsWindow, "history window in polls for the live dashboard")
	if err := fs.Parse(args); err != nil {
		return err
	}

	p, err := loadPresets(*configPath)
	if err != nil {
		return fmt.Errorf("repl: presets: %w", err)
	}

	limits := DefaultLimits()
	if *timeout > 0 {
		limits.Timeout = *timeout
	}

	b := NewBridge(*upstream, p, limits, strings.Split(*origins, ","), *trustProxy)
	if *sidekick != "" {
		origin, err := url.Parse(*sidekick)
		if err != nil {
			return fmt.Errorf("repl: sidekick: %w", err)
		}
		b.sidekick = origin
	}

	// The live dashboard is a child process, so a stop signal must reach it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	b.stats.start(ctx, *embTop, *upstream, *statsEvery, *statsWindowPolls)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           b.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// Bound the whole request read so a client cannot hold a connection
		// open by dribbling a body. WriteTimeout stays unset: /api/stats is an
		// unbounded SSE stream and a write deadline would cut it off.
		ReadTimeout: 30 * time.Second,
	}
	log.Printf("repl bridge listening on %s, upstream %s, %d preset(s)", *listen, *upstream, countPresets(p))
	return serve(ctx, srv)
}

// listenFor is the listener seam: tests substitute a signaling listener or a
// listen error without binding a fixed port.
var listenFor = net.Listen

// serve opens the listener and serves until ctx is canceled, returning nil for
// a graceful close and the real error otherwise.
func serve(ctx context.Context, srv *http.Server) error {
	ln, err := listenFor("tcp", srv.Addr)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// loadPresets derives the digest manifest from the same files the server
// preloaded: it reads the server's own config and hashes each script's bytes,
// so the digest a client sends is the digest of the loaded source rather than
// a transcribed one.
func loadPresets(configPath string) (presets, error) {
	p := presets{}
	if configPath == "" {
		return p, nil
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	for model, m := range cfg.Models {
		for _, entry := range m.Scripts {
			src, err := os.ReadFile(entry.Path)
			if err != nil {
				return nil, fmt.Errorf("model %q: %w", model, err)
			}
			//nolint:gosec // cache identity only, per Redis EVALSHA semantics
			sum := sha1.Sum(src)
			if p[model] == nil {
				p[model] = map[string]string{}
			}
			name := strings.TrimSuffix(filepath.Base(entry.Path), filepath.Ext(entry.Path))
			p[model][hex.EncodeToString(sum[:])] = name
		}
	}
	return p, nil
}

func countPresets(p presets) int {
	n := 0
	for _, digests := range p {
		n += len(digests)
	}
	return n
}
