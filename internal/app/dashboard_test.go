package app

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/sandrolain/entitybase/internal/adminui"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func TestRequireDashboardAssets(t *testing.T) {
	for _, tc := range []struct {
		name     string
		enabled  bool
		included bool
		wantErr  bool
	}{
		{"disabled without assets", false, false, false},
		{"disabled with assets", false, true, false},
		{"enabled with assets", true, true, false},
		{"enabled without assets", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := requireDashboardAssets(tc.enabled, tc.included)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && (!strings.Contains(err.Error(), "dashboard.enabled") || !strings.Contains(err.Error(), "dist-app")) {
				t.Fatalf("unclear missing dashboard error: %v", err)
			}
		})
	}
}

func TestRunRefusesDashboardWithoutAssets(t *testing.T) {
	if _, built := adminui.DashboardAssets(); built {
		t.Skip("dashboard assets are built into this binary")
	}
	c := testConfig(t)
	c.Dashboard.Enabled = true
	err := run(context.Background(), c, "test", func(_, _ net.Addr) {})
	if err == nil || !strings.Contains(err.Error(), "dashboard.enabled") {
		t.Fatalf("run error = %v, want a dashboard assets refusal", err)
	}
}

// dataFixture serves the data listener with real authentication and the API, optionally
// with MCP. It returns the listener with the dashboard mounted as run does, and the same
// listener without it, which share keys so one token works for both.
func dataFixture(t *testing.T, withMCPEnabled bool) (withDash, without http.Handler, sign func(audience, subject string) string) {
	t.Helper()
	c, _, sign := mcpTestConfig(t, false, func(c *config.Config) {
		c.Dashboard = config.DashboardConfig{
			Enabled: true, ClientID: "dashboard", AuthorizationURL: "https://issuer.example/authorize",
			TokenURL: "https://issuer.example/token", Scopes: []string{"openid"}, AudienceParameter: "audience",
		}
		c.MCP.Enabled = withMCPEnabled
		c.Auth.Audience = "rest"
	})
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cat, err := catalog.New(ctx, db, false)
	if err != nil {
		t.Fatal(err)
	}
	rest, err := auth.New(ctx, c.Auth)
	if err != nil {
		t.Fatal(err)
	}
	data := api.HandlerWithOptions(c.MaxBodySize, rest, nil, nil, cat)
	if c.MCP.Enabled {
		tokens, err := mcpVerifier(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		data = withMCP(data, c, tokens, nil, nil, cat, "test")
	}
	dashboard, err := adminui.NewDashboardHandler(fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<html>dashboard</html>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("app")},
	}, c.Dashboard, c.Auth)
	if err != nil {
		t.Fatal(err)
	}
	off := c
	off.Dashboard.Enabled = false
	return withDashboard(c, dashboard, data), withDashboard(off, dashboard, data), sign
}

func dataStatus(h http.Handler, path, bearer string) (int, string) {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestDashboardMountedOnDataListener(t *testing.T) {
	for _, withMCPEnabled := range []bool{false, true} {
		h, plain, sign := dataFixture(t, withMCPEnabled)
		token := sign("rest", "reader")
		for _, tc := range []struct {
			path, bearer string
			want         int
		}{
			{"/app", "", http.StatusPermanentRedirect},
			{"/app/", "", http.StatusOK},
			{"/app/assets/app.js", "", http.StatusOK},
			{"/app/config.json", "", http.StatusOK},
			{"/app/missing.js", "", http.StatusNotFound},
		} {
			if got, _ := dataStatus(h, tc.path, tc.bearer); got != tc.want {
				t.Errorf("mcp=%v %s status = %d, want %d", withMCPEnabled, tc.path, got, tc.want)
			}
		}
		// Every other route answers as it does without the dashboard.
		for _, path := range []string{"/api/v1/entities/notes", "/healthz", "/readyz", "/application", "/mcp", "/openapi.json"} {
			for _, bearer := range []string{"", token} {
				gotStatus, gotBody := dataStatus(h, path, bearer)
				wantStatus, wantBody := dataStatus(plain, path, bearer)
				if gotStatus != wantStatus || gotBody != wantBody {
					t.Errorf("mcp=%v %s bearer=%t: %d %q, without dashboard %d %q", withMCPEnabled, path, bearer != "", gotStatus, gotBody, wantStatus, wantBody)
				}
			}
		}
		if withMCPEnabled {
			if got, _ := dataStatus(h, "/mcp", ""); got != http.StatusUnauthorized {
				t.Errorf("/mcp without token status = %d, want 401", got)
			}
		}
	}
}

func TestDashboardDisabledAnswersAsUnknownPath(t *testing.T) {
	for _, withMCPEnabled := range []bool{false, true} {
		_, h, sign := dataFixture(t, withMCPEnabled)
		for _, bearer := range []string{"", sign("rest", "reader")} {
			unknownStatus, unknownBody := dataStatus(h, "/elsewhere", bearer)
			status, body := dataStatus(h, "/app/", bearer)
			if status != unknownStatus || body != unknownBody {
				t.Errorf("mcp=%v bearer=%t: /app/ = %d %q, unknown path = %d %q", withMCPEnabled, bearer != "", status, body, unknownStatus, unknownBody)
			}
			if status == http.StatusOK {
				t.Errorf("disabled dashboard served /app/")
			}
		}
	}
}

func TestWithDashboardLeavesDataUnchangedWhenDisabled(t *testing.T) {
	data := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	w := httptest.NewRecorder()
	withDashboard(config.Config{}, nil, data).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app/", nil))
	if w.Code != http.StatusTeapot {
		t.Fatalf("disabled dashboard status = %d, want the data handler", w.Code)
	}
}
