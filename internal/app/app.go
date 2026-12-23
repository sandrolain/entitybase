// Package app wires the store, the telemetry and the two HTTP listeners.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
	"github.com/sandrolain/entitybase/internal/telemetry"
)

// Run serves until ctx is canceled or a listener fails.
func Run(ctx context.Context, c config.Config, version string) error {
	return run(ctx, c, version, func(net.Addr, net.Addr) {})
}

func run(ctx context.Context, c config.Config, version string, ready func(data, admin net.Addr)) (err error) {
	tel, err := telemetry.Start(ctx, telemetry.Config{
		Endpoint: c.Telemetry.OTLPEndpoint,
		Insecure: c.Telemetry.Insecure,
		Headers:  c.Telemetry.Headers,
		Version:  version,
	})
	if err != nil {
		return err
	}
	slog.SetDefault(tel.Logger)
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), c.ShutdownTimeout)
		defer cancel()
		// An unreachable collector must not turn a clean stop into a failure.
		if telErr := tel.Shutdown(stop); telErr != nil {
			slog.Warn("telemetry shutdown", "error", telErr)
		}
	}()

	s, err := sqlite.Open(ctx, filepath.Join(c.DataDir, "entitybase.db"), sqlite.Options{
		BusyTimeout:  c.BusyTimeout,
		Synchronous:  c.Synchronous,
		ReadPoolSize: c.ReadPoolSize,
	})
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if closeErr := s.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close store: %w", closeErr))
		}
	}()

	cat, err := catalog.New(ctx, s)
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}
	var listenConfig net.ListenConfig
	dataListener, err := listenConfig.Listen(ctx, "tcp", c.DataAddress)
	if err != nil {
		return fmt.Errorf("data listener: %w", err)
	}
	adminListener, err := listenConfig.Listen(ctx, "tcp", c.AdminAddress)
	if err != nil {
		return errors.Join(fmt.Errorf("admin listener: %w", err), dataListener.Close())
	}

	servers := []*http.Server{
		newServer(telemetry.Instrument(httpx.LoopbackHost(dataListener.Addr(), api.Handler(c.MaxBodySize, cat)), "data")),
		newServer(telemetry.Instrument(httpx.LoopbackHost(adminListener.Addr(), admin.Handler(s, c.MaxBodySize, cat)), "admin")),
	}
	listeners := []net.Listener{dataListener, adminListener}
	failures := make(chan error, len(servers))
	for i, srv := range servers {
		go func() {
			serveErr := srv.Serve(listeners[i])
			if errors.Is(serveErr, http.ErrServerClosed) {
				serveErr = nil
			}
			failures <- serveErr
		}()
	}
	slog.Info("listening", "data", dataListener.Addr().String(), "admin", adminListener.Addr().String())
	ready(dataListener.Addr(), adminListener.Addr())

	pending := len(servers)
	select {
	case <-ctx.Done():
	case serveErr := <-failures:
		pending--
		err = fmt.Errorf("listener stopped: %w", serveErr)
	}

	stop, cancel := context.WithTimeout(context.Background(), c.ShutdownTimeout)
	defer cancel()
	for _, srv := range servers {
		if shutdownErr := srv.Shutdown(stop); shutdownErr != nil {
			err = errors.Join(err, shutdownErr, srv.Close())
		}
	}
	for range pending {
		err = errors.Join(err, <-failures)
	}
	return err
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelError),
	}
}
