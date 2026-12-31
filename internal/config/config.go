package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/goccy/go-yaml"
)

type Config struct {
	DataAddress     string          `yaml:"data_address"`
	AdminAddress    string          `yaml:"admin_address"`
	DataDir         string          `yaml:"data_dir"`
	BusyTimeout     time.Duration   `yaml:"busy_timeout"`
	Synchronous     string          `yaml:"synchronous"`
	ReadPoolSize    int             `yaml:"read_pool_size"`
	ShutdownTimeout time.Duration   `yaml:"shutdown_timeout"`
	MaxBodySize     int64           `yaml:"max_body_size"`
	Files           FilesConfig     `yaml:"files"`
	Telemetry       TelemetryConfig `yaml:"telemetry"`
	Auth            AuthConfig      `yaml:"auth"`
	RateLimit       RateLimitConfig `yaml:"rate_limit"`
	CORS            CORSConfig      `yaml:"cors"`
	Sync            SyncConfig      `yaml:"sync"`
	MCP             MCPConfig       `yaml:"mcp"`
	UI              UIConfig        `yaml:"ui"`
	Dashboard       DashboardConfig `yaml:"dashboard"`
	Secrets         SecretsConfig   `yaml:"secrets"`
}

// SecretsConfig names the file with the keys that encrypt secret fields.
type SecretsConfig struct {
	KeyFile string `yaml:"key_file"`
}

// UIConfig controls the optional admin console login configuration.
type UIConfig struct {
	Enabled bool `yaml:"enabled"`
	// Writes shows the editing commands; the API checks permissions either way.
	Writes            bool     `yaml:"writes"`
	ClientID          string   `yaml:"client_id"`
	AuthorizationURL  string   `yaml:"authorization_url"`
	TokenURL          string   `yaml:"token_url"`
	Scopes            []string `yaml:"scopes"`
	AudienceParameter string   `yaml:"audience_parameter"`
}

// login returns the OIDC settings of the admin console, validated as "ui".
func (c UIConfig) login() browserLogin {
	return browserLogin{section: "ui", label: "UI", clientID: c.ClientID, authorizationURL: c.AuthorizationURL, tokenURL: c.TokenURL, scopes: c.Scopes, audienceParameter: c.AudienceParameter}
}

// TokenOrigin returns the token endpoint origin allowed by the UI CSP.
func (c UIConfig) TokenOrigin() (string, error) {
	return tokenOrigin(c.TokenURL, "UI")
}

// DashboardConfig controls the optional content dashboard served under /app on the data listener.
// It takes the same login settings as the admin console, without the writes switch.
type DashboardConfig struct {
	Enabled           bool     `yaml:"enabled"`
	ClientID          string   `yaml:"client_id"`
	AuthorizationURL  string   `yaml:"authorization_url"`
	TokenURL          string   `yaml:"token_url"`
	Scopes            []string `yaml:"scopes"`
	AudienceParameter string   `yaml:"audience_parameter"`
}

// login returns the OIDC settings of the dashboard, validated as "dashboard".
func (c DashboardConfig) login() browserLogin {
	return browserLogin{section: "dashboard", label: "dashboard", clientID: c.ClientID, authorizationURL: c.AuthorizationURL, tokenURL: c.TokenURL, scopes: c.Scopes, audienceParameter: c.AudienceParameter}
}

// TokenOrigin returns the token endpoint origin allowed by the dashboard CSP.
func (c DashboardConfig) TokenOrigin() (string, error) {
	return tokenOrigin(c.TokenURL, "dashboard")
}

// browserLogin holds the OIDC settings shared by the browser apps. section names the
// configuration section in errors, and label names it in token origin errors.
type browserLogin struct {
	section, label    string
	clientID          string
	authorizationURL  string
	tokenURL          string
	scopes            []string
	audienceParameter string
}

// validate checks the settings of an enabled browser app. Login settings are
// only required when authentication is enabled.
func (l browserLogin) validate(authDisabled bool) error {
	if l.audienceParameter != "" && l.audienceParameter != "audience" && l.audienceParameter != "resource" {
		return fmt.Errorf("%s.audience_parameter must be audience, resource, or empty", l.section)
	}
	if !validLoginScopes(l.scopes) {
		return fmt.Errorf("%s.scopes must include openid and contain valid scopes", l.section)
	}
	if authDisabled {
		return nil
	}
	if strings.TrimSpace(l.clientID) == "" {
		return fmt.Errorf("%s.client_id is required when authentication is enabled", l.section)
	}
	if secure, valid := validateSecureURL(l.authorizationURL); !valid || !secure {
		return fmt.Errorf("%s.authorization_url is invalid", l.section)
	}
	if secure, valid := validateSecureURL(l.tokenURL); !valid || !secure {
		return fmt.Errorf("%s.token_url is invalid", l.section)
	}
	if _, err := tokenOrigin(l.tokenURL, l.label); err != nil {
		return fmt.Errorf("%s.token_url: %w", l.section, err)
	}
	return nil
}

// validLoginScopes reports whether scopes are non-empty, contain openid, and contain no
// empty scope or scope with spaces or control characters.
func validLoginScopes(scopes []string) bool {
	hasOpenID := false
	for _, scope := range scopes {
		if scope == "openid" {
			hasOpenID = true
		}
		if scope == "" {
			return false
		}
		for _, r := range scope {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return false
			}
		}
	}
	return hasOpenID
}

// tokenOrigin returns the origin of a token endpoint for a CSP connect-src. label names
// the configuration section in the error messages.
func tokenOrigin(raw, label string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return "", fmt.Errorf("invalid %s token URL origin", label)
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return "", fmt.Errorf("invalid %s token URL origin; use localhost instead of an IPv6 literal", label)
	}
	const allowed = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789.-"
	if strings.Trim(host, allowed) != "" {
		return "", fmt.Errorf("invalid %s token URL origin", label)
	}
	port := u.Port()
	if strings.Contains(u.Host, ":") && port == "" {
		return "", fmt.Errorf("invalid %s token URL port", label)
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strings.Trim(port, "0123456789") != "" {
			return "", fmt.Errorf("invalid %s token URL port", label)
		}
	}
	origin := u.Scheme + "://" + host
	if port != "" {
		origin += ":" + port
	}
	return origin, nil
}

type FilesConfig struct {
	MaxSize int64 `yaml:"max_size"`
	MinFree int64 `yaml:"min_free"`
}
type SyncConfig struct {
	TombstoneRetention time.Duration `yaml:"tombstone_retention"`
}

type CORSConfig struct {
	AllowedOrigins []string `yaml:"allowed_origins"`
}
type RateLimitConfig struct {
	Disabled          bool    `yaml:"disabled"`
	RequestsPerSecond float64 `yaml:"requests_per_second"`
	Burst             int     `yaml:"burst"`
}

// MCPConfig controls the MCP server for data access.
type MCPConfig struct {
	Enabled bool `yaml:"enabled"`
	// Audience is the aud claim of MCP tokens, distinct from the REST one.
	Audience string `yaml:"audience"`
	// ResourceURL is the public URL of /mcp; when set, OAuth discovery is published.
	ResourceURL string   `yaml:"resource_url"`
	Scopes      []string `yaml:"scopes"`
	// Writes registers the create, update and delete tools.
	Writes bool `yaml:"writes"`
}

type TelemetryConfig struct {
	OTLPEndpoint string            `yaml:"otlp_endpoint"`
	Insecure     bool              `yaml:"insecure"`
	Headers      map[string]string `yaml:"headers"`
}

func Defaults() Config {
	return Config{DataAddress: "127.0.0.1:8080", AdminAddress: "127.0.0.1:8081", DataDir: "./data", BusyTimeout: 5 * time.Second, Synchronous: "NORMAL", ReadPoolSize: 4, ShutdownTimeout: 10 * time.Second, MaxBodySize: 10 << 20, Files: FilesConfig{MaxSize: 100 << 20, MinFree: 1 << 30}, Telemetry: TelemetryConfig{Headers: map[string]string{}}, Auth: DefaultAuthConfig(), RateLimit: RateLimitConfig{RequestsPerSecond: 20, Burst: 40}, Sync: SyncConfig{TombstoneRetention: 720 * time.Hour}, MCP: MCPConfig{Scopes: []string{"openid", "offline_access"}}, UI: UIConfig{Scopes: []string{"openid"}, AudienceParameter: "audience"}, Dashboard: DashboardConfig{Scopes: []string{"openid"}, AudienceParameter: "audience"}}
}

// Load reads an optional YAML file, applies ENTITYBASE_* overrides, and validates the result.
func Load(path string) (Config, error) {
	c := Defaults()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return Config{}, err
		}
		if err = yaml.UnmarshalWithOptions(b, &c, yaml.Strict()); err != nil {
			return Config{}, err
		}
	}
	set := func(key string, dst *string) {
		if v, ok := os.LookupEnv("ENTITYBASE_" + key); ok {
			*dst = v
		}
	}
	set("DATA_ADDRESS", &c.DataAddress)
	set("ADMIN_ADDRESS", &c.AdminAddress)
	set("DATA_DIR", &c.DataDir)
	set("SYNCHRONOUS", &c.Synchronous)
	set("TELEMETRY_OTLP_ENDPOINT", &c.Telemetry.OTLPEndpoint)
	if v, ok := os.LookupEnv("ENTITYBASE_CORS_ALLOWED_ORIGINS"); ok {
		c.CORS.AllowedOrigins = splitList(v)
	}
	if v, ok := os.LookupEnv("ENTITYBASE_RATE_LIMIT_DISABLED"); ok {
		b, e := strconv.ParseBool(v)
		if e != nil {
			return Config{}, e
		}
		c.RateLimit.Disabled = b
	}
	if v, ok := os.LookupEnv("ENTITYBASE_RATE_LIMIT_REQUESTS_PER_SECOND"); ok {
		n, e := strconv.ParseFloat(v, 64)
		if e != nil {
			return Config{}, e
		}
		c.RateLimit.RequestsPerSecond = n
	}
	if v, ok := os.LookupEnv("ENTITYBASE_RATE_LIMIT_BURST"); ok {
		n, e := strconv.Atoi(v)
		if e != nil {
			return Config{}, e
		}
		c.RateLimit.Burst = n
	}
	for key, dst := range map[string]*string{
		"AUTH_ISSUER": &c.Auth.Issuer, "AUTH_AUDIENCE": &c.Auth.Audience,
		"AUTH_JWKS_URL": &c.Auth.JWKSURL, "AUTH_JWKS_FILE": &c.Auth.JWKSFile,
		"AUTH_CLAIMS_SUBJECT": &c.Auth.Claims.Subject, "AUTH_CLAIMS_ROLES": &c.Auth.Claims.Roles,
		"AUTH_CLAIMS_TENANT": &c.Auth.Claims.Tenant, "AUTH_ADMIN_ROLE": &c.Auth.AdminRole,
		"AUTH_GLOBAL_ADMIN_ROLE": &c.Auth.GlobalAdminRole,
	} {
		set(key, dst)
	}
	set("MCP_AUDIENCE", &c.MCP.Audience)
	set("MCP_RESOURCE_URL", &c.MCP.ResourceURL)
	set("SECRETS_KEY_FILE", &c.Secrets.KeyFile)
	if v, ok := os.LookupEnv("ENTITYBASE_MCP_SCOPES"); ok {
		c.MCP.Scopes = splitList(v)
	}
	for key, dst := range map[string]*string{"UI_CLIENT_ID": &c.UI.ClientID, "UI_AUTHORIZATION_URL": &c.UI.AuthorizationURL, "UI_TOKEN_URL": &c.UI.TokenURL, "UI_AUDIENCE_PARAMETER": &c.UI.AudienceParameter, "DASHBOARD_CLIENT_ID": &c.Dashboard.ClientID, "DASHBOARD_AUTHORIZATION_URL": &c.Dashboard.AuthorizationURL, "DASHBOARD_TOKEN_URL": &c.Dashboard.TokenURL, "DASHBOARD_AUDIENCE_PARAMETER": &c.Dashboard.AudienceParameter} {
		set(key, dst)
	}
	if v, ok := os.LookupEnv("ENTITYBASE_UI_SCOPES"); ok {
		c.UI.Scopes = splitList(v)
	}
	if v, ok := os.LookupEnv("ENTITYBASE_DASHBOARD_SCOPES"); ok {
		c.Dashboard.Scopes = splitList(v)
	}
	for key, dst := range map[string]*bool{"MCP_ENABLED": &c.MCP.Enabled, "MCP_WRITES": &c.MCP.Writes, "UI_ENABLED": &c.UI.Enabled, "UI_WRITES": &c.UI.Writes, "DASHBOARD_ENABLED": &c.Dashboard.Enabled} {
		if v, ok := os.LookupEnv("ENTITYBASE_" + key); ok {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return Config{}, fmt.Errorf("%s: %w", key, err)
			}
			*dst = b
		}
	}
	if v, ok := os.LookupEnv("ENTITYBASE_AUTH_DISABLED"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("AUTH_DISABLED: %w", err)
		}
		c.Auth.Disabled = b
	}
	if v, ok := os.LookupEnv("ENTITYBASE_AUTH_ALGORITHMS"); ok {
		c.Auth.Algorithms = strings.Split(v, ",")
		for i := range c.Auth.Algorithms {
			c.Auth.Algorithms[i] = strings.TrimSpace(c.Auth.Algorithms[i])
		}
	}
	for key, dst := range map[string]*time.Duration{"SYNC_TOMBSTONE_RETENTION": &c.Sync.TombstoneRetention, "BUSY_TIMEOUT": &c.BusyTimeout, "SHUTDOWN_TIMEOUT": &c.ShutdownTimeout, "AUTH_CLOCK_SKEW": &c.Auth.ClockSkew, "AUTH_REFRESH_INTERVAL": &c.Auth.RefreshInterval, "AUTH_MAX_STALE": &c.Auth.MaxStale} {
		if v, ok := os.LookupEnv("ENTITYBASE_" + key); ok {
			d, e := time.ParseDuration(v)
			if e != nil {
				return Config{}, fmt.Errorf("%s: %w", key, e)
			}
			*dst = d
		}
	}
	if v, ok := os.LookupEnv("ENTITYBASE_READ_POOL_SIZE"); ok {
		n, e := strconv.Atoi(v)
		if e != nil {
			return Config{}, e
		}
		c.ReadPoolSize = n
	}
	if v, ok := os.LookupEnv("ENTITYBASE_MAX_BODY_SIZE"); ok {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil {
			return Config{}, e
		}
		c.MaxBodySize = n
	}
	if v, ok := os.LookupEnv("ENTITYBASE_FILES_MAX_SIZE"); ok {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil {
			return Config{}, fmt.Errorf("FILES_MAX_SIZE: %w", e)
		}
		c.Files.MaxSize = n
	}
	if v, ok := os.LookupEnv("ENTITYBASE_FILES_MIN_FREE"); ok {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil {
			return Config{}, fmt.Errorf("FILES_MIN_FREE: %w", e)
		}
		c.Files.MinFree = n
	}
	if v, ok := os.LookupEnv("ENTITYBASE_TELEMETRY_INSECURE"); ok {
		b, e := strconv.ParseBool(v)
		if e != nil {
			return Config{}, e
		}
		c.Telemetry.Insecure = b
	}
	if v, ok := os.LookupEnv("ENTITYBASE_TELEMETRY_HEADERS"); ok {
		c.Telemetry.Headers = map[string]string{}
		for _, p := range strings.Split(v, ",") {
			kv := strings.SplitN(p, "=", 2)
			if len(kv) != 2 {
				return Config{}, fmt.Errorf("invalid telemetry header %q", p)
			}
			c.Telemetry.Headers[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	return c, c.Validate()
}
func (c Config) Validate() error {
	if c.DataAddress == "" || c.AdminAddress == "" || c.DataDir == "" {
		return fmt.Errorf("addresses and data_dir are required")
	}
	if c.BusyTimeout < 0 || c.ShutdownTimeout <= 0 || c.ReadPoolSize < 1 || c.MaxBodySize < 1 || c.Files.MaxSize <= 0 || c.Files.MinFree < 0 {
		return fmt.Errorf("timeouts, pool size, body size, and files.max_size must be positive")
	}
	if c.Synchronous != "NORMAL" && c.Synchronous != "FULL" {
		return fmt.Errorf("synchronous must be NORMAL or FULL")
	}
	if c.RateLimit.RequestsPerSecond <= 0 || c.RateLimit.Burst < 1 {
		return fmt.Errorf("rate_limit requests_per_second and burst must be positive")
	}
	if c.Sync.TombstoneRetention <= 0 {
		return fmt.Errorf("sync.tombstone_retention must be positive")
	}
	for _, origin := range c.CORS.AllowedOrigins {
		if !validOrigin(origin) {
			return fmt.Errorf("cors: invalid allowed origin %q", origin)
		}
	}
	if c.Auth.Disabled {
		for _, address := range []string{c.DataAddress, c.AdminAddress} {
			host, _, err := net.SplitHostPort(address)
			if err != nil || !IsLoopbackHost(host) {
				return fmt.Errorf("auth.disabled requires loopback data_address and admin_address")
			}
		}
	}
	if c.MCP.Enabled && !c.Auth.Disabled && (strings.TrimSpace(c.MCP.Audience) == "" || c.MCP.Audience == c.Auth.Audience) {
		return fmt.Errorf("mcp.audience is required and must differ from auth.audience")
	}
	if c.MCP.Enabled && !c.Auth.Disabled && c.MCP.ResourceURL != "" {
		if !validMCPResourceURL(c.MCP.ResourceURL) {
			return fmt.Errorf("mcp.resource_url must be an absolute HTTPS URL ending in /mcp without query or fragment")
		}
		if !validIssuerURL(c.Auth.Issuer) {
			return fmt.Errorf("auth.issuer must be an HTTPS URL without query or fragment when mcp.resource_url is set")
		}
		if len(c.MCP.Scopes) == 0 {
			return fmt.Errorf("mcp.scopes must list one or more scopes without spaces, quotes or backslashes")
		}
		for _, scope := range c.MCP.Scopes {
			if !validScopeToken(scope) {
				return fmt.Errorf("mcp.scopes must list one or more scopes without spaces, quotes or backslashes")
			}
		}
	}
	if c.UI.Enabled {
		if err := c.UI.login().validate(c.Auth.Disabled); err != nil {
			return err
		}
	}
	if c.Dashboard.Enabled {
		if err := c.Dashboard.login().validate(c.Auth.Disabled); err != nil {
			return err
		}
	}
	return c.Auth.Validate()
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func validOrigin(origin string) bool {
	if origin == "" || origin == "null" || origin == "*" || strings.TrimSpace(origin) != origin {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	// An origin is a serialized scheme/authority tuple; reject host forms that
	// url.Parse accepts but browsers do not serialize as an origin.
	return u.String() == origin && u.Hostname() != "" && !strings.ContainsAny(u.Host, "\\/\t\r\n")
}

// AuthConfig defines JWT verification and claim mapping settings.
type AuthConfig struct {
	Disabled        bool          `yaml:"disabled"`
	Issuer          string        `yaml:"issuer"`
	Audience        string        `yaml:"audience"`
	JWKSURL         string        `yaml:"jwks_url"`
	JWKSFile        string        `yaml:"jwks_file"`
	Algorithms      []string      `yaml:"algorithms"`
	ClockSkew       time.Duration `yaml:"clock_skew"`
	RefreshInterval time.Duration `yaml:"refresh_interval"`
	MaxStale        time.Duration `yaml:"max_stale"`
	Claims          ClaimsConfig  `yaml:"claims"`
	AdminRole       string        `yaml:"admin_role"`
	// GlobalAdminRole is required, with a tenant, to validate or publish definitions and to change entity status.
	GlobalAdminRole string `yaml:"global_admin_role"`
}

type ClaimsConfig struct {
	Subject string `yaml:"subject"`
	Roles   string `yaml:"roles"`
	Tenant  string `yaml:"tenant"`
}

func DefaultAuthConfig() AuthConfig {
	return AuthConfig{
		Disabled:        false,
		Algorithms:      []string{"RS256", "ES256", "EdDSA"},
		ClockSkew:       30 * time.Second,
		RefreshInterval: 15 * time.Minute,
		MaxStale:        time.Hour,
		Claims:          ClaimsConfig{Subject: "sub", Roles: "roles"},
	}
}

func (c AuthConfig) Validate() error {
	if !c.Disabled && (strings.TrimSpace(c.Issuer) == "" || strings.TrimSpace(c.Audience) == "" || strings.TrimSpace(c.AdminRole) == "" || (c.JWKSURL == "" && c.JWKSFile == "")) {
		return fmt.Errorf("auth: issuer, audience, admin_role and a JWKS source are required")
	}
	if c.JWKSURL != "" && c.JWKSFile != "" {
		return fmt.Errorf("auth: jwks_url and jwks_file are mutually exclusive")
	}
	if c.JWKSURL != "" {
		secure, valid := validateSecureURL(c.JWKSURL)
		if !valid {
			return fmt.Errorf("auth: invalid jwks_url")
		}
		if !secure {
			return fmt.Errorf("auth: jwks_url requires HTTPS except on loopback")
		}
	}
	if len(c.Algorithms) == 0 {
		return fmt.Errorf("auth: algorithms must not be empty")
	}
	for _, alg := range c.Algorithms {
		if !slices.Contains([]string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"}, alg) {
			return fmt.Errorf("auth: unsupported signing algorithm")
		}
	}
	if c.ClockSkew < 0 || c.ClockSkew > 2*time.Minute {
		return fmt.Errorf("auth: clock_skew must be between zero and 2m")
	}
	if c.RefreshInterval <= 0 || c.MaxStale <= 0 {
		return fmt.Errorf("auth: refresh_interval and max_stale must be positive")
	}
	for _, path := range []string{c.Claims.Subject, c.Claims.Roles, c.Claims.Tenant} {
		if path == "" {
			continue
		}
		for _, part := range strings.Split(path, ".") {
			if strings.TrimSpace(part) == "" || strings.TrimSpace(part) != part {
				return fmt.Errorf("auth: invalid claim path")
			}
		}
	}
	if c.Claims.Subject == "" || c.Claims.Roles == "" {
		return fmt.Errorf("auth: subject and roles claim paths are required")
	}
	return nil
}

func validMCPResourceURL(raw string) bool {
	if strings.TrimSpace(raw) != raw || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return false
	}
	// The URL also goes into a quoted header parameter.
	if strings.ContainsAny(raw, "?#%\"\\<>") {
		return false
	}
	secure, valid := validateSecureURL(raw)
	if !valid || !secure {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Path == "/mcp"
}

func validIssuerURL(raw string) bool {
	if strings.ContainsAny(raw, "?#") {
		return false
	}
	secure, valid := validateSecureURL(raw)
	return valid && secure
}

// validScopeToken reports whether scope is a non-empty RFC 6749 scope-token.
func validScopeToken(scope string) bool {
	if scope == "" {
		return false
	}
	for i := 0; i < len(scope); i++ {
		ch := scope[i]
		if ch != 0x21 && (ch < 0x23 || ch > 0x5B) && (ch < 0x5D || ch > 0x7E) {
			return false
		}
	}
	return true
}

func validateSecureURL(raw string) (secure, valid bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false, false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && IsLoopbackHost(u.Hostname())), true
}

// IsLoopbackHost reports whether host is localhost or a loopback IP literal.
func IsLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}
