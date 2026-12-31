package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaultsAndOverrides(t *testing.T) {
	for _, key := range []string{"DATA_ADDRESS", "ADMIN_ADDRESS", "DATA_DIR", "READ_POOL_SIZE", "SYNCHRONOUS", "SYNC_TOMBSTONE_RETENTION"} {
		t.Setenv("ENTITYBASE_"+key, "")
	}
	// Empty environment values are explicit overrides; clear them before checking defaults.
	for _, key := range []string{"DATA_ADDRESS", "ADMIN_ADDRESS", "DATA_DIR", "READ_POOL_SIZE", "SYNCHRONOUS", "SYNC_TOMBSTONE_RETENTION"} {
		_ = os.Unsetenv("ENTITYBASE_" + key)
	}
	if Defaults().Auth.Disabled {
		t.Fatal("authentication must be enabled by default")
	}
	if Defaults().RateLimit.RequestsPerSecond != 20 || Defaults().RateLimit.Burst != 40 {
		t.Fatalf("unexpected rate defaults: %#v", Defaults().RateLimit)
	}
	if Defaults().Files.MaxSize != 100<<20 {
		t.Fatalf("unexpected files.max_size default: %d", Defaults().Files.MaxSize)
	}
	if Defaults().UI.Enabled || Defaults().UI.Writes || Defaults().UI.AudienceParameter != "audience" || !reflect.DeepEqual(Defaults().UI.Scopes, []string{"openid"}) {
		t.Fatalf("unexpected UI defaults: %#v", Defaults().UI)
	}
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.DataAddress != "127.0.0.1:8080" || c.ReadPoolSize != 4 {
		t.Fatalf("unexpected defaults: %#v", c)
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err = os.WriteFile(p, []byte("data_dir: ./custom\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENTITYBASE_DATA_DIR", "./env")
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "./env" {
		t.Fatalf("override not applied: %q", c.DataDir)
	}
}

func TestUIConfigYAMLAndEnvironment(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	p := filepath.Join(t.TempDir(), "ui.yaml")
	if err := os.WriteFile(p, []byte("ui:\n  enabled: true\n  writes: true\n  client_id: yaml-client\n  authorization_url: https://issuer.example/authorize\n  token_url: https://issuer.example/token\n  scopes: [openid, profile]\n  audience_parameter: resource\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.UI.Enabled || !c.UI.Writes || c.UI.ClientID != "yaml-client" || c.UI.AuthorizationURL != "https://issuer.example/authorize" || c.UI.TokenURL != "https://issuer.example/token" || !reflect.DeepEqual(c.UI.Scopes, []string{"openid", "profile"}) || c.UI.AudienceParameter != "resource" {
		t.Fatalf("unexpected UI YAML: %#v", c.UI)
	}
	for key, value := range map[string]string{"ENABLED": "false", "WRITES": "false", "CLIENT_ID": "env-client", "AUTHORIZATION_URL": "http://localhost/authorize", "TOKEN_URL": "https://login.example/token", "SCOPES": "openid,email", "AUDIENCE_PARAMETER": ""} {
		t.Setenv("ENTITYBASE_UI_"+key, value)
	}
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.UI.Enabled || c.UI.Writes || c.UI.ClientID != "env-client" || c.UI.AuthorizationURL != "http://localhost/authorize" || c.UI.TokenURL != "https://login.example/token" || !reflect.DeepEqual(c.UI.Scopes, []string{"openid", "email"}) || c.UI.AudienceParameter != "" {
		t.Fatalf("unexpected UI environment overrides: %#v", c.UI)
	}
}

func TestUIConfigValidation(t *testing.T) {
	base := Defaults()
	base.Auth.Disabled = true
	base.UI.Enabled = true
	for _, value := range []string{"invalid", "Audience", "audiences"} {
		c := base
		c.UI.AudienceParameter = value
		if err := c.Validate(); err == nil {
			t.Errorf("audience_parameter %q should be rejected", value)
		}
	}
	for _, scopes := range [][]string{nil, {}, {"profile"}, {"openid", ""}, {"openid profile"}, {"openid\tprofile"}, {"openid\nprofile"}, {"open\u0085id"}} {
		c := base
		c.UI.Scopes = scopes
		if err := c.Validate(); err == nil {
			t.Errorf("scopes %#v should be rejected", scopes)
		}
	}
	// An inactive UI does not require login settings or validate its fields.
	c := Defaults()
	c.Auth.Disabled = true
	c.UI = UIConfig{ClientID: "", AuthorizationURL: "", TokenURL: "", Scopes: []string{""}, AudienceParameter: "bad"}
	if err := c.Validate(); err != nil {
		t.Fatalf("disabled UI with incomplete settings: %v", err)
	}
	// With auth disabled, enabled UI does not require OAuth login settings.
	c = base
	c.UI.ClientID, c.UI.AuthorizationURL, c.UI.TokenURL = "", "", ""
	if err := c.Validate(); err != nil {
		t.Fatalf("disabled auth should not require UI login settings: %v", err)
	}

	c = Defaults()
	c.UI.Enabled = true
	c.UI.ClientID = "client"
	c.Auth.Issuer, c.Auth.Audience, c.Auth.AdminRole, c.Auth.JWKSURL = "https://issuer.example", "entitybase", "admin", "https://issuer.example/jwks"
	for _, tc := range []struct {
		name string
		edit func(*UIConfig)
	}{
		{"client id", func(u *UIConfig) { u.ClientID = " " }},
		{"missing authorization URL", func(u *UIConfig) { u.AuthorizationURL = "" }},
		{"authorization URL userinfo", func(u *UIConfig) { u.AuthorizationURL = "https://user@issuer.example/auth" }},
		{"authorization URL fragment", func(u *UIConfig) { u.AuthorizationURL = "https://issuer.example/auth#fragment" }},
		{"authorization URL insecure", func(u *UIConfig) { u.AuthorizationURL = "http://issuer.example/auth" }},
		{"authorization URL invalid scheme", func(u *UIConfig) { u.AuthorizationURL = "ftp://issuer.example/auth" }},
		{"missing token URL", func(u *UIConfig) { u.TokenURL = "" }},
		{"token URL userinfo", func(u *UIConfig) { u.TokenURL = "https://user@issuer.example/token" }},
		{"token URL fragment", func(u *UIConfig) { u.TokenURL = "https://issuer.example/token#fragment" }},
		{"token URL insecure", func(u *UIConfig) { u.TokenURL = "http://issuer.example/token" }},
		{"token URL invalid scheme", func(u *UIConfig) { u.TokenURL = "ftp://issuer.example/token" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := c
			tc.edit(&cfg.UI)
			if err := cfg.Validate(); err == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
	for _, raw := range []string{"http://localhost/auth", "http://127.0.0.1:8080/auth"} {
		cfg := c
		cfg.UI.AuthorizationURL = raw
		cfg.UI.TokenURL = raw
		if err := cfg.Validate(); err != nil {
			t.Errorf("loopback URL %q: %v", raw, err)
		}
	}
	c.UI.TokenURL = "https://issuer.example/token"
	c.UI.AuthorizationURL = "http://[::1]/auth"
	if err := c.Validate(); err != nil {
		t.Errorf("IPv6 loopback authorization URL: %v", err)
	}
	for _, raw := range []string{"https://[::1]/token", "https://host.example:0/token", "https://host.example:65536/token", "https://host.example:abc/token"} {
		cfg := c
		cfg.UI.TokenURL = raw
		if err := cfg.Validate(); err == nil {
			t.Errorf("token URL %q should be rejected", raw)
		}
	}
	if _, err := (UIConfig{TokenURL: "https://[::1]/token"}).TokenOrigin(); err == nil || !strings.Contains(err.Error(), "localhost") {
		t.Errorf("IPv6 token origin error = %v, want localhost suggestion", err)
	}
}

func TestFilesMaxSizeConfig(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	path := filepath.Join(t.TempDir(), "files.yaml")
	if err := os.WriteFile(path, []byte("files:\n  max_size: 5242880\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.Files.MaxSize != 5242880 {
		t.Fatalf("yaml max size = %d, err=%v", cfg.Files.MaxSize, err)
	}
	t.Setenv("ENTITYBASE_FILES_MAX_SIZE", "7340032")
	cfg, err = Load(path)
	if err != nil || cfg.Files.MaxSize != 7340032 {
		t.Fatalf("env max size = %d, err=%v", cfg.Files.MaxSize, err)
	}
	for _, value := range []string{"0", "-1", "bad"} {
		t.Setenv("ENTITYBASE_FILES_MAX_SIZE", value)
		if _, err := Load(""); err == nil {
			t.Errorf("expected invalid files max size %q", value)
		}
	}
}

func TestFilesMinFreeConfig(t *testing.T) {
	if Defaults().Files.MinFree != 1<<30 {
		t.Fatalf("default min_free=%d", Defaults().Files.MinFree)
	}
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	t.Setenv("ENTITYBASE_FILES_MIN_FREE", "0")
	cfg, err := Load("")
	if err != nil || cfg.Files.MinFree != 0 {
		t.Fatalf("min_free=%d err=%v", cfg.Files.MinFree, err)
	}
	for _, value := range []string{"-1", "bad"} {
		t.Setenv("ENTITYBASE_FILES_MIN_FREE", value)
		if _, err := Load(""); err == nil {
			t.Errorf("expected invalid min_free %q", value)
		}
	}
}
func TestSyncTombstoneRetention(t *testing.T) {
	if Defaults().Sync.TombstoneRetention != 720*time.Hour {
		t.Fatal("expected 720 hours of tombstone retention by default")
	}
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	path := filepath.Join(t.TempDir(), "sync.yaml")
	if err := os.WriteFile(path, []byte("sync:\n  tombstone_retention: 48h\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.Sync.TombstoneRetention != 48*time.Hour {
		t.Fatalf("retention=%s, err=%v", cfg.Sync.TombstoneRetention, err)
	}
	t.Setenv("ENTITYBASE_SYNC_TOMBSTONE_RETENTION", "72h")
	cfg, err = Load(path)
	if err != nil || cfg.Sync.TombstoneRetention != 72*time.Hour {
		t.Fatalf("retention=%s, err=%v", cfg.Sync.TombstoneRetention, err)
	}
	t.Setenv("ENTITYBASE_SYNC_TOMBSTONE_RETENTION", "0s")
	if _, err := Load(path); err == nil {
		t.Fatal("expected invalid retention")
	}
	t.Setenv("ENTITYBASE_SYNC_TOMBSTONE_RETENTION", "-1h")
	if _, err := Load(path); err == nil {
		t.Fatal("expected negative retention to fail")
	}
}

func TestRateLimitEnvironmentAndValidation(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	t.Setenv("ENTITYBASE_RATE_LIMIT_DISABLED", "true")
	t.Setenv("ENTITYBASE_RATE_LIMIT_REQUESTS_PER_SECOND", "3.5")
	t.Setenv("ENTITYBASE_RATE_LIMIT_BURST", "7")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !c.RateLimit.Disabled || c.RateLimit.RequestsPerSecond != 3.5 || c.RateLimit.Burst != 7 {
		t.Fatalf("rate config: %#v", c.RateLimit)
	}
	c.RateLimit.Burst = 0
	if c.Validate() == nil {
		t.Fatal("expected invalid rate limit")
	}
}

func TestCORSAllowedOriginsConfig(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	t.Setenv("ENTITYBASE_CORS_ALLOWED_ORIGINS", "http://localhost:5173, https://spa.example:8443")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"http://localhost:5173", "https://spa.example:8443"}
	if !reflect.DeepEqual(c.CORS.AllowedOrigins, want) {
		t.Fatalf("allowed origins = %#v, want %#v", c.CORS.AllowedOrigins, want)
	}
	t.Setenv("ENTITYBASE_CORS_ALLOWED_ORIGINS", "  ")
	c, err = Load("")
	if err != nil || len(c.CORS.AllowedOrigins) != 0 {
		t.Fatalf("empty origins should disable CORS: origins=%#v err=%v", c.CORS.AllowedOrigins, err)
	}
	for _, origin := range []string{"*", "null", "http://spa.example/", "https://spa.example/path", "ftp://spa.example", "http://user@spa.example", "http://spa.example?x=1", "https://spa.example#fragment", "http://spa.example:abc", " http://spa.example"} {
		t.Run(origin, func(t *testing.T) {
			c := Defaults()
			c.CORS.AllowedOrigins = []string{origin}
			if err := c.Validate(); err == nil {
				t.Fatalf("expected invalid origin %q", origin)
			}
		})
	}
}
func TestLoadRejectsUnknownAndInvalid(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(p, []byte("unknown: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("expected unknown field error")
	}
	c := Defaults()
	c.Synchronous = "OFF"
	if c.Validate() == nil {
		t.Fatal("expected validation error")
	}
}

func TestAuthConfigValidation(t *testing.T) {
	base := DefaultAuthConfig()
	base.Disabled = false
	base.Issuer = "https://issuer.example"
	base.Audience = "entitybase"
	base.JWKSURL = "https://issuer.example/jwks"
	base.AdminRole = "admin"
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*AuthConfig)
	}{
		{"issuer", func(c *AuthConfig) { c.Issuer = "" }},
		{"audience", func(c *AuthConfig) { c.Audience = "" }},
		{"admin role", func(c *AuthConfig) { c.AdminRole = "" }},
		{"no source", func(c *AuthConfig) { c.JWKSURL = "" }},
		{"two sources", func(c *AuthConfig) { c.JWKSFile = "keys.json" }},
		{"insecure URL", func(c *AuthConfig) { c.JWKSURL = "http://issuer.example/jwks" }},
		{"invalid URL", func(c *AuthConfig) { c.JWKSURL = "https:///jwks" }},
		{"none", func(c *AuthConfig) { c.Algorithms = []string{"none"} }},
		{"HS256", func(c *AuthConfig) { c.Algorithms = []string{"HS256"} }},
		{"unknown alg", func(c *AuthConfig) { c.Algorithms = []string{"unknown"} }},
		{"no alg", func(c *AuthConfig) { c.Algorithms = nil }},
		{"skew", func(c *AuthConfig) { c.ClockSkew = 121 * time.Second }},
		{"negative skew", func(c *AuthConfig) { c.ClockSkew = -time.Second }},
		{"refresh", func(c *AuthConfig) { c.RefreshInterval = 0 }},
		{"stale", func(c *AuthConfig) { c.MaxStale = 0 }},
		{"claim path", func(c *AuthConfig) { c.Claims.Roles = "realm..roles" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.change(&c)
			if c.Validate() == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
	for _, source := range []string{"http://localhost/jwks", "http://127.0.0.1:8000/jwks", "http://[::1]/jwks"} {
		c := base
		c.JWKSURL = source
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAuthLoad(t *testing.T) {
	defaults := DefaultAuthConfig()
	if defaults.Disabled || defaults.ClockSkew != 30*time.Second || defaults.RefreshInterval != 15*time.Minute || defaults.MaxStale != time.Hour || !reflect.DeepEqual(defaults.Algorithms, []string{"RS256", "ES256", "EdDSA"}) || defaults.Claims.Subject != "sub" || defaults.Claims.Roles != "roles" {
		t.Fatalf("unexpected defaults: %#v", defaults)
	}
	p := filepath.Join(t.TempDir(), "auth.yaml")
	if err := os.WriteFile(p, []byte("auth:\n  disabled: false\n  issuer: https://issuer.example\n  audience: entitybase\n  jwks_file: keys.json\n  admin_role: admin\n  global_admin_role: root\n  claims:\n    roles: realm_access.roles\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Auth.Claims.Subject != "sub" || c.Auth.Claims.Roles != "realm_access.roles" || c.Auth.GlobalAdminRole != "root" || c.Auth.ClockSkew != 30*time.Second {
		t.Fatalf("unexpected YAML config: %#v", c.Auth)
	}
	for k, v := range map[string]string{"DISABLED": "false", "ISSUER": "https://other.example", "AUDIENCE": "other", "JWKS_FILE": "", "JWKS_URL": "https://other.example/keys", "ALGORITHMS": "RS512, EdDSA", "CLOCK_SKEW": "10s", "REFRESH_INTERVAL": "1m", "MAX_STALE": "5m", "CLAIMS_SUBJECT": "user.id", "CLAIMS_ROLES": "user.roles", "CLAIMS_TENANT": "user.tenant", "GLOBAL_ADMIN_ROLE": "global-owner", "ADMIN_ROLE": "owner"} {
		t.Setenv("ENTITYBASE_AUTH_"+k, v)
	}
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	want := AuthConfig{Issuer: "https://other.example", Audience: "other", JWKSURL: "https://other.example/keys", Algorithms: []string{"RS512", "EdDSA"}, ClockSkew: 10 * time.Second, RefreshInterval: time.Minute, MaxStale: 5 * time.Minute, Claims: ClaimsConfig{Subject: "user.id", Roles: "user.roles", Tenant: "user.tenant"}, AdminRole: "owner", GlobalAdminRole: "global-owner"}
	if !reflect.DeepEqual(c.Auth, want) {
		t.Fatalf("auth overrides = %#v, want %#v", c.Auth, want)
	}
}

func TestDisabledRequiresLoopback(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8080", "127.1.2.3:8080", "[::1]:8080", "localhost:8080", "0.0.0.0:8080", "[::]:8080", ":8080", "example.com:8080", "192.168.1.1:8080", "127.0.0.1"} {
		t.Run(address, func(t *testing.T) {
			want := address == "127.0.0.1:8080" || address == "127.1.2.3:8080" || address == "[::1]:8080" || address == "localhost:8080"
			for _, admin := range []bool{false, true} {
				c := Defaults()
				c.Auth.Disabled = true
				if admin {
					c.AdminAddress = address
				} else {
					c.DataAddress = address
				}
				if got := c.Validate() == nil; got != want {
					t.Fatalf("admin=%v: valid=%v, want %v", admin, got, want)
				}
			}
		})
	}
}

func TestMCPResourceDefaults(t *testing.T) {
	if Defaults().MCP.ResourceURL != "" || !reflect.DeepEqual(Defaults().MCP.Scopes, []string{"openid", "offline_access"}) {
		t.Fatalf("unexpected MCP resource defaults: %#v", Defaults().MCP)
	}
}

func TestMCPResourceYAMLAndEnvironment(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	p := filepath.Join(t.TempDir(), "mcp.yaml")
	if err := os.WriteFile(p, []byte("mcp:\n  enabled: true\n  audience: mcp\n  resource_url: https://api.example/mcp\n  scopes: [openid, email]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.MCP.ResourceURL != "https://api.example/mcp" || !reflect.DeepEqual(c.MCP.Scopes, []string{"openid", "email"}) {
		t.Fatalf("unexpected MCP YAML: %#v", c.MCP)
	}
	t.Setenv("ENTITYBASE_MCP_RESOURCE_URL", "http://localhost:9000/mcp")
	t.Setenv("ENTITYBASE_MCP_SCOPES", "openid, offline_access")
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.MCP.ResourceURL != "http://localhost:9000/mcp" || !reflect.DeepEqual(c.MCP.Scopes, []string{"openid", "offline_access"}) {
		t.Fatalf("unexpected MCP environment overrides: %#v", c.MCP)
	}
}

func TestMCPResourceValidation(t *testing.T) {
	base := Defaults()
	base.Auth.Issuer, base.Auth.Audience, base.Auth.AdminRole, base.Auth.JWKSURL = "https://issuer.example", "entitybase", "admin", "https://issuer.example/jwks"
	base.MCP = MCPConfig{Enabled: true, Audience: "entitybase-mcp", ResourceURL: "https://api.example/mcp", Scopes: []string{"openid"}}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"http://localhost:8080/mcp", "http://127.0.0.1/mcp", "https://api.example/mcp", "https://api.example:8443/mcp"} {
		c := base
		c.MCP.ResourceURL = raw
		if err := c.Validate(); err != nil {
			t.Errorf("resource_url %q: %v", raw, err)
		}
	}
	for _, raw := range []string{"/mcp", "api.example/mcp", "http://api.example/mcp", "ftp://api.example/mcp", "https://user@api.example/mcp", "https://api.example/mcp?", "https://api.example/mcp?x=1", "https://api.example/mcp#", "https://api.example/mcp#fragment", "https://api.example/", "https://api.example/mcp/", "https://api.example/other", "https://api.example/%6dcp", "https://a\"b.example/mcp", " https://api.example/mcp", "https://api.example/mcp\n"} {
		c := base
		c.MCP.ResourceURL = raw
		if err := c.Validate(); err == nil {
			t.Errorf("resource_url %q should be rejected", raw)
		}
	}
	for _, scopes := range [][]string{nil, {}, {""}, {"openid", ""}, {"openid profile"}, {`"openid"`}, {`open\id`}, {"openid\tprofile"}, {"open\u00e9id"}} {
		c := base
		c.MCP.Scopes = scopes
		if err := c.Validate(); err == nil {
			t.Errorf("scopes %#v should be rejected", scopes)
		}
	}
	c := base
	c.MCP.Scopes = []string{"openid", "offline_access", "urn:example:read-only!#[]~"}
	if err := c.Validate(); err != nil {
		t.Errorf("valid scope tokens rejected: %v", err)
	}
	disabled := map[string]func(*Config){
		"MCP disabled":       func(c *Config) { c.MCP.Enabled = false },
		"authentication off": func(c *Config) { c.Auth.Disabled = true },
		"empty resource URL": func(c *Config) { c.MCP.ResourceURL = "" },
	}
	for name, edit := range disabled {
		c := base
		c.MCP.ResourceURL = "/relative"
		c.MCP.Scopes = []string{""}
		edit(&c)
		if err := c.Validate(); err != nil {
			t.Errorf("%s should skip MCP resource validation: %v", name, err)
		}
	}
}

func TestMCPIssuerValidation(t *testing.T) {
	base := Defaults()
	base.Auth.Audience, base.Auth.AdminRole, base.Auth.JWKSURL = "entitybase", "admin", "https://issuer.example/jwks"
	base.MCP = MCPConfig{Enabled: true, Audience: "entitybase-mcp", ResourceURL: "https://api.example/mcp", Scopes: []string{"openid"}}
	for _, raw := range []string{"https://issuer.example", "https://issuer.example/realms/app", "https://issuer.example/realms/app/", "http://localhost:8080/realms/app", "http://127.0.0.1:8080"} {
		c := base
		c.Auth.Issuer = raw
		if err := c.Validate(); err != nil {
			t.Errorf("issuer %q: %v", raw, err)
		}
	}
	for _, raw := range []string{"urn:example:idp", "http://issuer.example", "https://issuer.example?", "https://issuer.example?x=1", "https://issuer.example#", "https://issuer.example#fragment", "https://issuer.example/realms?"} {
		c := base
		c.Auth.Issuer = raw
		if err := c.Validate(); err == nil {
			t.Errorf("issuer %q should be rejected with resource_url", raw)
		}
	}
	c := base
	c.Auth.Issuer = "urn:example:idp"
	c.MCP.ResourceURL = ""
	if err := c.Validate(); err != nil {
		t.Errorf("issuer without resource_url: %v", err)
	}
}

func TestSecretsKeyFileConfig(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	t.Setenv("ENTITYBASE_SECRETS_KEY_FILE", "")
	_ = os.Unsetenv("ENTITYBASE_SECRETS_KEY_FILE")
	if Defaults().Secrets.KeyFile != "" {
		t.Fatalf("secrets.key_file default = %q", Defaults().Secrets.KeyFile)
	}
	c, err := Load("")
	if err != nil || c.Secrets.KeyFile != "" {
		t.Fatalf("default key file = %q, err=%v", c.Secrets.KeyFile, err)
	}
	p := filepath.Join(t.TempDir(), "secrets.yaml")
	if err = os.WriteFile(p, []byte("secrets:\n  key_file: /etc/entitybase/keys\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(p)
	if err != nil || c.Secrets.KeyFile != "/etc/entitybase/keys" {
		t.Fatalf("yaml key file = %q, err=%v", c.Secrets.KeyFile, err)
	}
	t.Setenv("ENTITYBASE_SECRETS_KEY_FILE", "/run/secrets/keys")
	c, err = Load(p)
	if err != nil || c.Secrets.KeyFile != "/run/secrets/keys" {
		t.Fatalf("environment key file = %q, err=%v", c.Secrets.KeyFile, err)
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err = os.WriteFile(bad, []byte("secrets:\n  key: /etc/entitybase/keys\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(bad); err == nil {
		t.Fatal("expected unknown secrets field error")
	}
}

func TestDashboardConfigDefaults(t *testing.T) {
	d := Defaults().Dashboard
	if d.Enabled || d.ClientID != "" || d.AuthorizationURL != "" || d.TokenURL != "" || d.AudienceParameter != "audience" || !reflect.DeepEqual(d.Scopes, []string{"openid"}) {
		t.Fatalf("unexpected dashboard defaults: %#v", d)
	}
}

func TestDashboardConfigYAMLAndEnvironment(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	p := filepath.Join(t.TempDir(), "dashboard.yaml")
	if err := os.WriteFile(p, []byte("dashboard:\n  enabled: true\n  client_id: yaml-client\n  authorization_url: https://issuer.example/authorize\n  token_url: https://issuer.example/token\n  scopes: [openid, profile]\n  audience_parameter: resource\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Dashboard.Enabled || c.Dashboard.ClientID != "yaml-client" || c.Dashboard.AuthorizationURL != "https://issuer.example/authorize" || c.Dashboard.TokenURL != "https://issuer.example/token" || !reflect.DeepEqual(c.Dashboard.Scopes, []string{"openid", "profile"}) || c.Dashboard.AudienceParameter != "resource" {
		t.Fatalf("unexpected dashboard YAML: %#v", c.Dashboard)
	}
	if c.UI.Enabled || c.UI.ClientID != "" {
		t.Fatalf("dashboard YAML changed the ui section: %#v", c.UI)
	}
	for key, value := range map[string]string{"ENABLED": "false", "CLIENT_ID": "env-client", "AUTHORIZATION_URL": "http://localhost/authorize", "TOKEN_URL": "https://login.example/token", "SCOPES": "openid,email", "AUDIENCE_PARAMETER": ""} {
		t.Setenv("ENTITYBASE_DASHBOARD_"+key, value)
	}
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Dashboard.Enabled || c.Dashboard.ClientID != "env-client" || c.Dashboard.AuthorizationURL != "http://localhost/authorize" || c.Dashboard.TokenURL != "https://login.example/token" || !reflect.DeepEqual(c.Dashboard.Scopes, []string{"openid", "email"}) || c.Dashboard.AudienceParameter != "" {
		t.Fatalf("unexpected dashboard environment overrides: %#v", c.Dashboard)
	}
}

func TestDashboardConfigRejectsWrites(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	p := filepath.Join(t.TempDir(), "dashboard.yaml")
	if err := os.WriteFile(p, []byte("dashboard:\n  enabled: true\n  writes: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("dashboard.writes must not be a known setting")
	}
}

func TestDashboardEnabledEnvironmentRejectsInvalidBoolean(t *testing.T) {
	t.Setenv("ENTITYBASE_AUTH_DISABLED", "true")
	t.Setenv("ENTITYBASE_DASHBOARD_ENABLED", "maybe")
	_, err := Load("")
	if err == nil || !strings.Contains(err.Error(), "DASHBOARD_ENABLED") {
		t.Fatalf("invalid dashboard enabled error = %v", err)
	}
}

func TestDashboardConfigValidation(t *testing.T) {
	base := Defaults()
	base.Auth.Disabled = true
	base.Dashboard.Enabled = true
	for _, value := range []string{"invalid", "Audience", "audiences"} {
		c := base
		c.Dashboard.AudienceParameter = value
		err := c.Validate()
		if err == nil || !strings.HasPrefix(err.Error(), "dashboard.audience_parameter") {
			t.Errorf("audience_parameter %q error = %v, want dashboard.audience_parameter", value, err)
		}
	}
	for _, scopes := range [][]string{nil, {}, {"profile"}, {"openid", ""}, {"openid profile"}, {"openid\tprofile"}} {
		c := base
		c.Dashboard.Scopes = scopes
		err := c.Validate()
		if err == nil || !strings.HasPrefix(err.Error(), "dashboard.scopes") {
			t.Errorf("scopes %#v error = %v, want dashboard.scopes", scopes, err)
		}
	}
	c := Defaults()
	c.Auth.Disabled = true
	c.Dashboard = DashboardConfig{ClientID: "", AuthorizationURL: "", TokenURL: "", Scopes: []string{""}, AudienceParameter: "bad"}
	if err := c.Validate(); err != nil {
		t.Fatalf("disabled dashboard with incomplete settings: %v", err)
	}
	c = base
	c.Dashboard.ClientID, c.Dashboard.AuthorizationURL, c.Dashboard.TokenURL = "", "", ""
	if err := c.Validate(); err != nil {
		t.Fatalf("disabled auth should not require dashboard login settings: %v", err)
	}

	c = Defaults()
	c.Dashboard.Enabled = true
	c.Dashboard.ClientID = "client"
	c.Dashboard.AuthorizationURL = "https://issuer.example/authorize"
	c.Dashboard.TokenURL = "https://issuer.example/token"
	c.Auth.Issuer, c.Auth.Audience, c.Auth.AdminRole, c.Auth.JWKSURL = "https://issuer.example", "entitybase", "admin", "https://issuer.example/jwks"
	if err := c.Validate(); err != nil {
		t.Fatalf("valid dashboard login: %v", err)
	}
	for _, tc := range []struct {
		name, prefix string
		edit         func(*DashboardConfig)
	}{
		{"client id", "dashboard.client_id", func(d *DashboardConfig) { d.ClientID = " " }},
		{"missing authorization URL", "dashboard.authorization_url", func(d *DashboardConfig) { d.AuthorizationURL = "" }},
		{"authorization URL insecure", "dashboard.authorization_url", func(d *DashboardConfig) { d.AuthorizationURL = "http://issuer.example/auth" }},
		{"missing token URL", "dashboard.token_url", func(d *DashboardConfig) { d.TokenURL = "" }},
		{"token URL fragment", "dashboard.token_url", func(d *DashboardConfig) { d.TokenURL = "https://issuer.example/token#fragment" }},
		{"token URL IPv6", "dashboard.token_url", func(d *DashboardConfig) { d.TokenURL = "https://[::1]/token" }},
		{"token URL port", "dashboard.token_url", func(d *DashboardConfig) { d.TokenURL = "https://host.example:0/token" }},
		{"scopes", "dashboard.scopes", func(d *DashboardConfig) { d.Scopes = []string{"profile"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := c
			tc.edit(&cfg.Dashboard)
			err := cfg.Validate()
			if err == nil || !strings.HasPrefix(err.Error(), tc.prefix) {
				t.Fatalf("error = %v, want prefix %q", err, tc.prefix)
			}
		})
	}
	if _, err := (DashboardConfig{TokenURL: "https://[::1]/token"}).TokenOrigin(); err == nil || !strings.Contains(err.Error(), "dashboard") || !strings.Contains(err.Error(), "localhost") {
		t.Errorf("dashboard token origin error = %v, want dashboard and localhost", err)
	}
}

func TestUIErrorsNameTheUISection(t *testing.T) {
	c := Defaults()
	c.Auth.Disabled = true
	c.UI.Enabled = true
	c.UI.AudienceParameter = "bad"
	if err := c.Validate(); err == nil || err.Error() != "ui.audience_parameter must be audience, resource, or empty" {
		t.Fatalf("ui error = %v", err)
	}
	c.UI.AudienceParameter = "audience"
	c.Auth.Disabled = false
	c.Auth.Issuer, c.Auth.Audience, c.Auth.AdminRole, c.Auth.JWKSURL = "https://issuer.example", "entitybase", "admin", "https://issuer.example/jwks"
	c.UI.ClientID = "client"
	c.UI.AuthorizationURL = "https://issuer.example/authorize"
	c.UI.TokenURL = "https://[::1]/token"
	if err := c.Validate(); err == nil || err.Error() != "ui.token_url: invalid UI token URL origin; use localhost instead of an IPv6 literal" {
		t.Fatalf("ui token error = %v", err)
	}
}
