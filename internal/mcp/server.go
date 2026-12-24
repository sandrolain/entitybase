package mcp

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
)

// Options configures the MCP server.
type Options struct {
	Catalog     *catalog.Catalog
	Sink        audit.Sink
	TenantClaim string
	Version     string
	MaxBodySize int64
	// Writes registers the tools that change records.
	Writes bool
	// AllowedOrigins lists the browser origins that may call the endpoint.
	AllowedOrigins []string
}

// Server builds MCP servers bound to the identity of a caller.
type Server struct {
	options Options
	data    http.Handler
}

// New returns a server over the data API.
func New(options Options) *Server {
	return &Server{options: options, data: api.Service(options.MaxBodySize, options.TenantClaim, options.Sink, options.Catalog)}
}

// session returns a server whose tools act as the identity found in the
// context returned by identity, which is evaluated at every call.
func (s *Server) session(identity func(context.Context) (context.Context, error)) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "entitybase", Version: s.options.Version}, nil)
	(&tools{server: s, identity: identity}).register(server)
	return server
}

// Handler serves the Streamable HTTP transport. It expects the authentication
// middleware to have run, and keeps no session: every request is verified.
func (s *Server) Handler() http.Handler {
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		verified := r.Context()
		return s.session(func(ctx context.Context) (context.Context, error) {
			return auth.Propagate(ctx, verified), nil
		})
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !slices.Contains(s.options.AllowedOrigins, origin) {
			httpx.WriteProblem(w, http.StatusForbidden, "Forbidden")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, s.options.MaxBodySize)
		// A batch would run many tools for a single rate limited request.
		body := bufio.NewReader(r.Body)
		if first, err := body.Peek(1); err == nil && first[0] != '{' {
			httpx.WriteProblem(w, http.StatusBadRequest, "A single JSON-RPC message is required")
			return
		}
		r.Body = struct {
			io.Reader
			io.Closer
		}{body, r.Body}
		handler.ServeHTTP(w, r)
	})
}

// Run serves one local client. identity is called before each tool, so an
// expired token stops working.
func (s *Server) Run(ctx context.Context, transport mcp.Transport, identity func(context.Context) (context.Context, error)) error {
	return s.session(identity).Run(ctx, transport)
}
