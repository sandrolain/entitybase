package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/lestrrat-go/jwx/v3/jwt"
	"github.com/sandrolain/entitybase/internal/config"
)

// Identity contains the verified claims used for authorization.
type Identity struct {
	Subject string
	Roles   []string
	Tenant  string
}

// Verifier verifies signed JWTs against a configured JWKS source.
type Verifier struct {
	cfg   config.AuthConfig
	cache *keyCache
	now   func() time.Time
}

// Option configures a verifier.
type Option func(*http.Client)

// WithHTTPClient supplies an HTTP client whose transport can be customized.
func WithHTTPClient(client *http.Client) Option {
	return func(dst *http.Client) {
		if client != nil {
			*dst = *client
		}
	}
}

// New validates configuration and loads the initial key set.
func New(ctx context.Context, cfg config.AuthConfig, opts ...Option) (*Verifier, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.Algorithms = slices.Clone(cfg.Algorithms)
	v := &Verifier{cfg: cfg, now: time.Now}
	if cfg.Disabled {
		return v, nil
	}
	client := &http.Client{}
	for _, opt := range opts {
		opt(client)
	}
	if client.Timeout <= 0 || client.Timeout > 10*time.Second {
		client.Timeout = 10 * time.Second
	}
	redirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) >= 10 {
			return errors.New("JWKS redirect rejected")
		}
		if redirect != nil {
			return redirect(req, via)
		}
		return nil
	}
	v.cache = &keyCache{cfg: cfg, client: client, now: func() time.Time { return v.now() }}
	if err := v.Reload(ctx); err != nil {
		return nil, err
	}
	return v, nil
}

// TenantClaim returns the configured tenant claim path.
func (v *Verifier) TenantClaim() string { return v.cfg.Claims.Tenant }

// GlobalAdminRole returns the optional role required to validate or publish definitions and change entity status when tenant authentication is enabled.
func (v *Verifier) GlobalAdminRole() string { return v.cfg.GlobalAdminRole }

// Reload refreshes the JWKS without discarding the previous set on failure.
func (v *Verifier) Reload(ctx context.Context) error {
	if v.cache == nil {
		return errors.New("authentication disabled")
	}
	return v.cache.reload(ctx)
}

// ReloadAll refreshes every configured verifier and reports any failure.
func ReloadAll(ctx context.Context, verifiers ...*Verifier) error {
	var errs []error
	for _, verifier := range verifiers {
		if verifier != nil {
			if err := verifier.Reload(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// Verify verifies a compact JWT and maps its claims to an identity.
func (v *Verifier) Verify(ctx context.Context, token string) (Identity, error) {
	if v.cache == nil {
		return Identity{}, errors.New("authentication disabled")
	}
	if err := ctx.Err(); err != nil {
		return Identity{}, err
	}
	msg, err := jws.ParseString(token, jws.WithCompact())
	if err != nil || len(msg.Signatures()) != 1 {
		return Identity{}, errors.New("invalid JWT format")
	}
	headers := msg.Signatures()[0].ProtectedHeaders()
	if headers == nil {
		return Identity{}, errors.New("missing JWT headers")
	}
	if b64, present := headers.B64(); present && !b64 {
		return Identity{}, errors.New("JWT payload encoding rejected")
	}
	alg, ok := headers.Algorithm()
	if !ok || !slices.Contains(v.cfg.Algorithms, alg.String()) {
		return Identity{}, errors.New("JWT algorithm rejected")
	}
	kid, ok := headers.KeyID()
	if !ok || strings.TrimSpace(kid) == "" {
		return Identity{}, errors.New("missing JWT key ID")
	}
	key, err := v.cache.key(ctx, kid)
	if err != nil {
		return Identity{}, err
	}
	if !compatibleKey(key, alg) {
		return Identity{}, errors.New("JWT key rejected")
	}
	payload, err := jws.Verify([]byte(token), jws.WithKey(alg, key), jws.WithValidateKey(true), jws.WithCompact(), jws.WithCritValidation(true), jws.WithContext(ctx))
	if err != nil {
		return Identity{}, errors.New("invalid JWT signature")
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil || claims == nil {
		return Identity{}, errors.New("invalid JWT claims")
	}
	if _, ok := claims[jwt.ExpirationKey].(float64); !ok {
		return Identity{}, errors.New("missing or invalid expiration claim")
	}
	if nbf, present := claims[jwt.NotBeforeKey]; present {
		if _, ok := nbf.(float64); !ok {
			return Identity{}, errors.New("invalid not-before claim")
		}
	}
	// Parse the claims only after the compact signature has been verified.
	verified, err := jwt.ParseInsecure(payload)
	if err != nil {
		return Identity{}, errors.New("invalid JWT claims")
	}
	if err := jwt.Validate(verified, jwt.WithIssuer(v.cfg.Issuer), jwt.WithAudience(v.cfg.Audience), jwt.WithRequiredClaim(jwt.ExpirationKey), jwt.WithAcceptableSkew(v.cfg.ClockSkew), jwt.WithClock(jwt.ClockFunc(v.now)), jwt.WithContext(ctx)); err != nil {
		return Identity{}, errors.New("invalid JWT registered claims")
	}
	return v.identity(claims)
}

func compatibleKey(key jwk.Key, alg jwa.SignatureAlgorithm) bool {
	if expected, ok := key.Algorithm(); ok && expected.String() != alg.String() {
		return false
	}
	if use, ok := key.KeyUsage(); ok && use != string(jwk.ForSignature) {
		return false
	}
	if ops, ok := key.KeyOps(); ok && !slices.Contains(ops, jwk.KeyOpVerify) {
		return false
	}
	// Check both key type and EC curve before asking the library to verify.
	switch alg.String() {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		return key.KeyType() == jwa.RSA()
	case "ES256", "ES384", "ES512", "EdDSA":
		var curve jwa.EllipticCurveAlgorithm
		if key.Get("crv", &curve) != nil {
			return false
		}
		switch alg.String() {
		case "ES256":
			return key.KeyType() == jwa.EC() && curve == jwa.P256()
		case "ES384":
			return key.KeyType() == jwa.EC() && curve == jwa.P384()
		case "ES512":
			return key.KeyType() == jwa.EC() && curve == jwa.P521()
		case "EdDSA":
			return key.KeyType() == jwa.OKP() && curve == jwa.Ed25519()
		}
	}
	return false
}

func claimAt(claims map[string]any, path string) any {
	var value any = claims
	for _, part := range strings.Split(path, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[part]
	}
	return value
}

func (v *Verifier) identity(claims map[string]any) (Identity, error) {
	subject, _ := claimAt(claims, v.cfg.Claims.Subject).(string)
	if strings.TrimSpace(subject) == "" {
		return Identity{}, errors.New("missing or invalid subject claim")
	}
	id := Identity{Subject: subject, Roles: []string{}}
	if v.cfg.Claims.Tenant != "" {
		id.Tenant, _ = claimAt(claims, v.cfg.Claims.Tenant).(string)
		if strings.TrimSpace(id.Tenant) == "" {
			return Identity{}, errors.New("missing or invalid tenant claim")
		}
	}
	if value := claimAt(claims, v.cfg.Claims.Roles); value != nil {
		roles, ok := value.([]any)
		if !ok {
			return Identity{}, errors.New("invalid roles claim")
		}
		for _, role := range roles {
			s, ok := role.(string)
			if !ok {
				return Identity{}, errors.New("invalid roles claim")
			}
			id.Roles = append(id.Roles, s)
		}
	}
	return id, nil
}
