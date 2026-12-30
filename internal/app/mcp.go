package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/mcp"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

// mcpTokenEnv holds the token of the local stdio client.
const mcpTokenEnv = "ENTITYBASE_MCP_TOKEN"

// mcpVerifier accepts only tokens issued for the MCP endpoint.
func mcpVerifier(ctx context.Context, c config.Config) (*auth.Verifier, error) {
	settings := c.Auth
	settings.Audience = c.MCP.Audience
	return auth.New(ctx, settings)
}

func mcpOptions(c config.Config, cat *catalog.Catalog, sink audit.Sink, version string) mcp.Options {
	return mcp.Options{
		Catalog: cat, Sink: sink, TenantClaim: c.Auth.Claims.Tenant, Version: version,
		MaxBodySize: c.MaxBodySize, Writes: c.MCP.Writes, AllowedOrigins: c.CORS.AllowedOrigins,
	}
}

// withMCP routes /mcp to the MCP server, behind its own token verification.
func withMCP(data http.Handler, c config.Config, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, cat *catalog.Catalog, version string) http.Handler {
	denied := func(r *http.Request, actor string, status int) {
		if sink != nil {
			sink.Record(audit.Entry("access_denied", actor, r.Method, r.URL.Path, status))
		}
	}
	handler := mcp.New(mcpOptions(c, cat, sink, version)).Handler()
	// Anonymous requests are never accepted while authentication is enabled.
	if !c.Auth.Disabled {
		handler = requireToken(handler)
	}
	if limiter != nil {
		handler = limiter.MiddlewareAudit(verifier, handler, false, denied)
	} else {
		handler = verifier.MiddlewareAudit(handler, false, denied)
	}
	mux := http.NewServeMux()
	if c.MCP.ResourceURL != "" && !c.Auth.Disabled {
		metadata := sdkauth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
			Resource: c.MCP.ResourceURL, AuthorizationServers: []string{c.Auth.Issuer},
			ScopesSupported: c.MCP.Scopes, BearerMethodsSupported: []string{"header"},
		})
		limitedMetadata := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
			if limiter != nil && !limiter.AllowAnonymousIP(w, r) {
				return
			}
			metadata.ServeHTTP(w, r)
		})
		mux.Handle("/.well-known/oauth-protected-resource", limitedMetadata)
		mux.Handle("/.well-known/oauth-protected-resource/mcp", limitedMetadata)
		resource, _ := url.Parse(c.MCP.ResourceURL)
		challenge := `Bearer resource_metadata="` + resource.Scheme + "://" + resource.Host + `/.well-known/oauth-protected-resource/mcp", scope="` + strings.Join(c.MCP.Scopes, " ") + `"`
		protected := handler
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			protected.ServeHTTP(handlerWithChallenge{ResponseWriter: w, challenge: challenge}, r)
		})
	}
	mux.Handle("/mcp", handler)
	mux.Handle("/", data)
	return mux
}

type handlerWithChallenge struct {
	http.ResponseWriter
	challenge string
}

func (w handlerWithChallenge) WriteHeader(status int) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", w.challenge)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w handlerWithChallenge) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.FromContext(r.Context()); !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// MCPStdio serves MCP on standard input and output, for local development. It
// opens the data directory itself, so no server may be running on it.
func MCPStdio(ctx context.Context, c config.Config, version string) error {
	return serveLocalMCP(ctx, c, version, &sdk.StdioTransport{})
}

func serveLocalMCP(ctx context.Context, c config.Config, version string, transport sdk.Transport) (err error) {
	if !c.MCP.Enabled {
		return errors.New("mcp.enabled is false")
	}
	lock, err := lockDataDir(c.DataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	verifier, err := mcpVerifier(ctx, c)
	if err != nil {
		return fmt.Errorf("initialize authentication: %w", err)
	}
	token := os.Getenv(mcpTokenEnv)
	identity := func(ctx context.Context) (context.Context, error) { return verifier.Authenticate(ctx, token) }
	if _, err := identity(ctx); err != nil {
		return fmt.Errorf("%s is not a valid token for the MCP audience: %w", mcpTokenEnv, err)
	}
	// As over HTTP, there is no subject to limit when authentication is disabled.
	if !c.RateLimit.Disabled && !c.Auth.Disabled {
		limiter := auth.NewLimiter(c.RateLimit.RequestsPerSecond, c.RateLimit.Burst)
		original := identity
		identity = func(ctx context.Context) (context.Context, error) {
			verified, err := original(ctx)
			if err != nil {
				return nil, err
			}
			id, ok := auth.FromContext(verified)
			if !ok {
				return nil, errors.New("authentication failed")
			}
			if allowed, _ := limiter.AllowSubject(id.Subject); !allowed {
				return nil, errors.New("rate limit exceeded")
			}
			return verified, nil
		}
	}
	s, err := sqlite.Open(ctx, databasePath(c.DataDir), sqlite.Options{BusyTimeout: c.BusyTimeout, Synchronous: c.Synchronous, ReadPoolSize: c.ReadPoolSize})
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() { err = errors.Join(err, s.Close()) }()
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
	err = mcp.New(mcpOptions(c, cat, sink, version)).Run(ctx, transport, identity)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
