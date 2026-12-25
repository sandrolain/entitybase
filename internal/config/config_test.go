package config

import (
	"os"
	"path/filepath"
	"reflect"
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
