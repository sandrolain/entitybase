// Package app wires the store, the telemetry and the two HTTP listeners.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/adminui"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/files"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
	"github.com/sandrolain/entitybase/internal/telemetry"
	"github.com/sandrolain/entitybase/internal/webhook"
)

// Run serves until ctx is canceled or a listener fails.
func Run(ctx context.Context, c config.Config, version string) error {
	return run(ctx, c, version, func(net.Addr, net.Addr) {})
}

func run(ctx context.Context, c config.Config, version string, ready func(data, admin net.Addr)) (err error) {
	assets, uiIncluded := adminui.Assets()
	if err := requireUIAssets(c.UI.Enabled, uiIncluded); err != nil {
		return err
	}
	dashboardAssets, dashboardIncluded := adminui.DashboardAssets()
	if err := requireDashboardAssets(c.Dashboard.Enabled, dashboardIncluded); err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	var uiHandler http.Handler
	if c.UI.Enabled {
		uiHandler, err = adminui.NewHandler(assets, c.UI, c.Auth)
		if err != nil {
			return fmt.Errorf("initialize admin UI: %w", err)
		}
	}
	var dashboardHandler http.Handler
	if c.Dashboard.Enabled {
		dashboardHandler, err = adminui.NewDashboardHandler(dashboardAssets, c.Dashboard, c.Auth)
		if err != nil {
			return fmt.Errorf("initialize content dashboard: %w", err)
		}
	}
	var keys *secrets.Keyring
	if c.Secrets.KeyFile != "" {
		keys, err = secrets.Load(c.Secrets.KeyFile)
		if err != nil {
			return fmt.Errorf("secrets.key_file: %w", err)
		}
	}
	lock, err := lockDataDir(c.DataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()

	verifier, err := auth.New(ctx, c.Auth)
	if err != nil {
		return fmt.Errorf("initialize authentication: %w", err)
	}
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
	if c.Auth.Disabled {
		slog.Warn("authentication disabled; listeners restricted to loopback")
	}
	if !c.Auth.Disabled && c.Auth.Claims.Tenant != "" && c.Auth.GlobalAdminRole == "" {
		slog.Warn("tenant authentication is enabled without a global admin role; no one can validate or publish definitions or change entity status")
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), c.ShutdownTimeout)
		defer cancel()
		// An unreachable collector must not turn a clean stop into a failure.
		if telErr := tel.Shutdown(stop); telErr != nil {
			slog.Warn("telemetry shutdown", "error", telErr)
		}
	}()

	s, err := sqlite.Open(ctx, databasePath(c.DataDir), sqlite.Options{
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
	if missing, checkErr := missingSecretRecipients(ctx, s, keys); checkErr != nil {
		slog.WarnContext(ctx, "check secret key recipients", "error", checkErr)
	} else if len(missing) > 0 {
		warnMissingSecretRecipients(ctx, missing)
	}

	if err := s.PurgeTombstones(ctx, time.Now().Add(-c.Sync.TombstoneRetention)); err != nil {
		slog.ErrorContext(ctx, "purge tombstones", "error", err)
	}

	cat, err := catalog.New(ctx, s, !c.Auth.Disabled && c.Auth.Claims.Tenant != "")
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}
	sink := audit.New(s)
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), c.ShutdownTimeout)
		defer cancel()
		err = errors.Join(err, sink.Close(stop))
	}()
	var limiter *auth.Limiter
	if !c.RateLimit.Disabled {
		limiter = auth.NewLimiter(c.RateLimit.RequestsPerSecond, c.RateLimit.Burst)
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
	defer startWebhookWorker(ctx, s, cat)()

	if c.Auth.Disabled && (!dataListener.Addr().(*net.TCPAddr).IP.IsLoopback() || !adminListener.Addr().(*net.TCPAddr).IP.IsLoopback()) {
		return errors.Join(fmt.Errorf("auth.disabled requires loopback listeners"), dataListener.Close(), adminListener.Close())
	}

	blobs, err := files.Open(filepath.Join(c.DataDir, "files"))
	if err != nil {
		return errors.Join(fmt.Errorf("open file store: %w", err), dataListener.Close(), adminListener.Close())
	}
	defer func() { err = errors.Join(err, blobs.Close()) }()
	defer startFileCleanupWithBackup(ctx, s, blobs, databaseBackupPath(c.DataDir))()
	dataHandler := api.HandlerWithSecrets(c.MaxBodySize, verifier, limiter, sink, blobs, c.Files.MaxSize, c.Files.MinFree, keys, cat)
	var tokens *auth.Verifier
	if c.MCP.Enabled {
		tokens, err = mcpVerifier(ctx, c)
		if err != nil {
			return errors.Join(fmt.Errorf("initialize MCP authentication: %w", err), dataListener.Close(), adminListener.Close())
		}
		dataHandler = withMCP(dataHandler, c, tokens, limiter, sink, cat, version)
	}
	dataHandler = withDashboard(c, dashboardHandler, dataHandler)
	reloadJWKS := func(ctx context.Context) error {
		if tokens != nil {
			return auth.ReloadAll(ctx, verifier, tokens)
		}
		return verifier.Reload(ctx)
	}
	adminHandler := admin.HandlerWithSecrets(s, c.MaxBodySize, verifier, limiter, sink, reloadJWKS, keys != nil, cat)
	if c.UI.Enabled {
		adminHandler = routeAdminUI(uiHandler, adminHandler)
	}
	servers := []*http.Server{
		newServer(telemetry.Instrument(httpx.CORS(httpx.LoopbackHost(dataListener.Addr(), dataHandler), c.CORS.AllowedOrigins), "data")),
		newServer(telemetry.Instrument(httpx.LoopbackHost(adminListener.Addr(), adminHandler), "admin")),
	}
	if c.Auth.JWKSFile != "" {
		defer startReloadOnHUP(ctx, sink, verifier, tokens)()
	}
	defer startTombstoneCleanup(ctx, s, c.Sync.TombstoneRetention)()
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

func routeAdminUI(ui, adminHandler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ui" || strings.HasPrefix(r.URL.Path, "/ui/") {
			ui.ServeHTTP(w, r)
			return
		}
		adminHandler.ServeHTTP(w, r)
	})
}

func requireUIAssets(enabled, included bool) error {
	if enabled && !included {
		return fmt.Errorf("ui.enabled is true but the admin UI is not included in this binary; run task build")
	}
	return nil
}

func requireDashboardAssets(enabled, included bool) error {
	if enabled && !included {
		return fmt.Errorf("dashboard.enabled is true but the content dashboard is not included in this binary; build its assets into internal/adminui/dist-app and rebuild")
	}
	return nil
}

// withDashboard serves the content dashboard under /app on the data listener. Its files
// need no token; every other path reaches data unchanged.
func withDashboard(c config.Config, dashboard, data http.Handler) http.Handler {
	if !c.Dashboard.Enabled {
		return data
	}
	return routeDashboard(dashboard, data)
}

func routeDashboard(dashboard, data http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app" || strings.HasPrefix(r.URL.Path, "/app/") {
			dashboard.ServeHTTP(w, r)
			return
		}
		data.ServeHTTP(w, r)
	})
}

func startWebhookWorker(ctx context.Context, db *sqlite.DB, cat *catalog.Catalog) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		webhook.New(db, cat, slog.Default()).Run(ctx)
	}()
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		fire := func() {
			for {
				n, err := db.FireSchedules(ctx, time.Now(), 100)
				if err != nil {
					if ctx.Err() == nil {
						slog.ErrorContext(ctx, "fire scheduled webhooks", "error", err)
					}
					return
				}
				if n < 100 {
					return
				}
			}
		}
		fire()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				fire()
			}
		}
	}()
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := db.PurgeDeliveries(ctx, time.Now().UTC().Add(-7*24*time.Hour)); err != nil && ctx.Err() == nil {
					slog.ErrorContext(ctx, "purge webhook deliveries", "error", err)
				}
			}
		}
	}()
	go func() { wg.Wait(); close(done) }()
	return func() { cancel(); <-done }
}

func startTombstoneCleanup(ctx context.Context, db *sqlite.DB, retention time.Duration) func() {
	return startTombstoneCleanupEvery(ctx, db, retention, time.Hour)
}

func startTombstoneCleanupEvery(ctx context.Context, db *sqlite.DB, retention, interval time.Duration) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := db.PurgeTombstones(ctx, time.Now().Add(-retention)); err != nil && ctx.Err() == nil {
					slog.ErrorContext(ctx, "purge tombstones", "error", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func startFileCleanupEvery(ctx context.Context, db *sqlite.DB, blobs *files.Store, grace, interval time.Duration) func() {
	return startFileCleanupEveryWithBackup(ctx, db, blobs, "", grace, interval)
}

func startFileCleanupWithBackup(ctx context.Context, db *sqlite.DB, blobs *files.Store, backupPath string) func() {
	return startFileCleanupEveryWithBackup(ctx, db, blobs, backupPath, 24*time.Hour, time.Hour)
}

func startFileCleanupEveryWithBackup(ctx context.Context, db *sqlite.DB, blobs *files.Store, backupPath string, grace, interval time.Duration) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sweep := func() {
			existing := func(ctx context.Context, ids []string) (map[string]bool, error) {
				return db.ExistingFilesWithBackup(ctx, ids, backupPath)
			}
			if _, err := blobs.Sweep(ctx, time.Now().Add(-grace), existing); err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "sweep orphan files", "error", err)
			}
		}
		sweep()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweep()
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// startReloadOnHUP returns a stop function that cancels and joins the
// listener even when run exits before its parent context is canceled.
func startReloadOnHUP(ctx context.Context, sink audit.Sink, verifiers ...*auth.Verifier) func() {
	ctx, cancel := context.WithCancel(ctx)
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer signal.Stop(c)
		reloadOnHUP(ctx, sink, c, verifiers...)
	}()
	return func() {
		cancel()
		<-done
	}
}

func reloadOnHUP(ctx context.Context, sink audit.Sink, c <-chan os.Signal, verifiers ...*auth.Verifier) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c:
			err := auth.ReloadAll(ctx, verifiers...)
			action, status := "jwks_reload_success", 204
			if err != nil {
				action, status = "jwks_reload_failure", 503
				slog.Warn("JWKS reload failed", "error", err)
			}
			sink.Record(audit.Entry(action, "system", "SIGHUP", "", status))
		}
	}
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
