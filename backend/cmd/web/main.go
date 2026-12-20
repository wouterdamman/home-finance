// Command web serves the built SPA and proxies /api, /auth and /integrations
// to the backend. It is the only thing the Gateway talks to.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/wouterdamman/home-finance/internal/webserver"
)

// HTTP timeouts. This server sits in front of the API, so its limits must be
// at least the API's (cmd/server: header 10s, read 60s, write 120s, idle
// 120s), otherwise the proxy would cut off requests the backend would still
// have served. The slowest legitimate requests are the xlsx import (20 MiB
// multipart upload, parsed inside the request) and the xlsx export; a 20 MiB
// body over a slow mobile uplink can take a while, hence the generous read
// and write limits. Headers stay tight: they are tiny.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 120 * time.Second
	writeTimeout      = 180 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 64 << 10
	// Shorter than the k8s default 30s termination grace period.
	shutdownTimeout = 20 * time.Second
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	staticDir := os.Getenv("STATIC_DIR")
	if staticDir == "" {
		return errors.New("STATIC_DIR is required")
	}
	if st, err := os.Stat(staticDir); err != nil || !st.IsDir() {
		return fmt.Errorf("STATIC_DIR %q is not a readable directory", staticDir)
	}
	backend, err := webserver.ParseBackendURL(os.Getenv("BACKEND_URL"))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           webserver.New(staticDir, backend),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	serveErr := make(chan error, 1)
	go func() {
		slog.Info("web starting", "addr", srv.Addr, "backend", backend.Redacted())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	slog.Info("shutdown signal received, draining")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown failed, closing connections", "err", err)
		srv.Close()
	}
	slog.Info("shutdown complete")
	return nil
}
