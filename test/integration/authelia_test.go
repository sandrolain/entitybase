//go:build integration

package integration

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/secretsclient"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

const autheliaOrigin = "https://auth.eb.localhost:8443"

func TestAutheliaIntegration(t *testing.T) {
	ctx := context.Background()
	certPEM, keyPEM, oidcPEM := developmentKeys(t)
	configuration, err := os.ReadFile("../../deploy/compose/authelia/configuration.yml")
	if err != nil {
		t.Fatal(err)
	}
	users, err := os.ReadFile("../../deploy/compose/authelia/users.yml")
	if err != nil {
		t.Fatal(err)
	}

	nw, err := network.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := nw.Remove(ctx); err != nil {
			t.Errorf("remove test network: %v", err)
		}
	})

	authelia, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "authelia/authelia:4.39.28",
			ExposedPorts: []string{"8443/tcp"},
			Networks:     []string{nw.Name},
			NetworkAliases: map[string][]string{
				nw.Name: {"auth.eb.localhost"},
			},
			Env: map[string]string{"X_AUTHELIA_CONFIG_FILTERS": "template"},
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(string(configuration)), ContainerFilePath: "/config/configuration.yml", FileMode: 0644},
				{Reader: strings.NewReader(string(users)), ContainerFilePath: "/config/users.yml", FileMode: 0644},
				{Reader: strings.NewReader(string(certPEM)), ContainerFilePath: "/secrets/tls.crt", FileMode: 0644},
				{Reader: strings.NewReader(string(keyPEM)), ContainerFilePath: "/secrets/tls.key", FileMode: 0600},
				{Reader: strings.NewReader(string(oidcPEM)), ContainerFilePath: "/secrets/oidc.pem", FileMode: 0600},
			},
			WaitingFor: wait.ForHTTP("/api/health").WithPort("8443/tcp").WithTLS(true, trustOnly(t, certPEM)).WithStatusCodeMatcher(func(status int) bool { return status == http.StatusOK }).WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := authelia.Terminate(ctx); err != nil {
			t.Errorf("terminate Authelia: %v", err)
		}
	})

	mapped, err := authelia.MappedPort(ctx, "8443/tcp")
	if err != nil {
		t.Fatal(err)
	}
	authClient := autheliaClient(t, mapped.Port(), certPEM)

	entitybase, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			FromDockerfile: dockerfile(),
			ExposedPorts:   []string{"8080/tcp", "8081/tcp"},
			Networks:       []string{nw.Name},
			Env: map[string]string{
				"ENTITYBASE_ADMIN_ADDRESS":               "0.0.0.0:8081",
				"ENTITYBASE_AUTH_ISSUER":                 autheliaOrigin,
				"ENTITYBASE_AUTH_AUDIENCE":               "entitybase",
				"ENTITYBASE_AUTH_JWKS_URL":               autheliaOrigin + "/jwks.json",
				"ENTITYBASE_AUTH_CLAIMS_ROLES":           "groups",
				"ENTITYBASE_AUTH_ADMIN_ROLE":             "admin",
				"ENTITYBASE_UI_ENABLED":                  "true",
				"ENTITYBASE_UI_CLIENT_ID":                "entitybase-admin-ui",
				"ENTITYBASE_UI_AUTHORIZATION_URL":        autheliaOrigin + "/api/oidc/authorization",
				"ENTITYBASE_UI_TOKEN_URL":                autheliaOrigin + "/api/oidc/token",
				"ENTITYBASE_UI_SCOPES":                   "openid,groups,profile",
				"ENTITYBASE_DASHBOARD_ENABLED":           "true",
				"ENTITYBASE_DASHBOARD_CLIENT_ID":         "entitybase-dashboard",
				"ENTITYBASE_DASHBOARD_AUTHORIZATION_URL": autheliaOrigin + "/api/oidc/authorization",
				"ENTITYBASE_DASHBOARD_TOKEN_URL":         autheliaOrigin + "/api/oidc/token",
				"ENTITYBASE_DASHBOARD_SCOPES":            "openid,groups,profile",
				"SSL_CERT_FILE":                          "/certs/tls.crt",
				"ENTITYBASE_SECRETS_KEY_FILE":            "/secrets/keys",
			},
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(string(certPEM)), ContainerFilePath: "/certs/tls.crt", FileMode: 0644},
				{Reader: strings.NewReader(secrets.GenerateKey()), ContainerFilePath: "/secrets/keys", FileMode: 0644},
			},
			WaitingFor: wait.ForHTTP("/healthz").WithPort("8080/tcp").WithStatusCodeMatcher(func(status int) bool { return status == http.StatusNoContent }).WithStartupTimeout(120 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		if entitybase != nil {
			if logs, logErr := entitybase.Logs(ctx); logErr == nil {
				output, _ := io.ReadAll(logs)
				t.Log(string(output))
			}
			_ = entitybase.Terminate(ctx)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := entitybase.Terminate(ctx); err != nil {
			t.Errorf("terminate Entitybase: %v", err)
		}
	})
	dataURL := containerURL(t, ctx, entitybase, "8080/tcp")
	adminURL := containerURL(t, ctx, entitybase, "8081/tcp")
	dataClient := &http.Client{Timeout: 15 * time.Second}
	adminClient := &http.Client{Timeout: 15 * time.Second}

	serviceToken := clientCredentials(t, authClient)
	annaToken := userToken(t, authClient, "anna", "entitybase-cli", "http://127.0.0.1:47992/callback", "openid groups")
	lucaToken := userToken(t, authClient, "luca", "entitybase-cli", "http://127.0.0.1:47992/callback", "openid groups")

	definition := `{"name":"notes","schema":{"type":"object","required":["text"],"properties":{"text":{"type":"string"},"owner":{"type":"string","readOnly":true}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub || $auth.sub = \"reminders\"","create":"owner = $auth.sub"}}`
	request(t, adminClient, http.MethodPost, adminURL+"/_admin/v1/entities", annaToken, definition, http.StatusCreated)
	request(t, adminClient, http.MethodPost, adminURL+"/_admin/v1/entities", lucaToken, definition, http.StatusForbidden)
	created := request(t, dataClient, http.MethodPost, dataURL+"/api/v1/entities/notes", serviceToken, `{"text":"hello"}`, http.StatusCreated)
	location := created.Header.Get("Location")
	if location == "" {
		t.Fatal("created record response has no Location")
	}
	request(t, dataClient, http.MethodGet, dataURL+location, annaToken, "", http.StatusNotFound)
	request(t, dataClient, http.MethodGet, dataURL+location, serviceToken, "", http.StatusOK)
	request(t, dataClient, http.MethodGet, dataURL+location, serviceToken+"x", "", http.StatusUnauthorized)

	t.Run("service account secrets", func(t *testing.T) {
		definition := `{"name":"service_secrets","schema":{"type":"object","required":["name","readers"],"properties":{"name":{"type":"string"},"readers":{"type":"array","items":{"type":"string"}}}},"indexes":["name"],"unique":[["name"]],"secrets":{"value":{}},"rules":{"read":"$auth.sub != \"nobody\"","create":"$auth.roles contains \"admin\"","update":"$auth.roles contains \"admin\"","reveal":"readers contains $auth.sub"}}`
		request(t, adminClient, http.MethodPost, adminURL+"/_admin/v1/entities", annaToken, definition, http.StatusCreated)
		request(t, dataClient, http.MethodPost, dataURL+"/api/v1/entities/service_secrets", annaToken, `{"name":"own","readers":["reminders"]}`, http.StatusCreated)
		request(t, dataClient, http.MethodPost, dataURL+"/api/v1/entities/service_secrets", annaToken, `{"name":"other","readers":["another-service"]}`, http.StatusCreated)

		operator, err := secretsclient.New(dataURL, secretsclient.StaticToken(annaToken), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"own", "other"} {
			if err := operator.Set(ctx, "service_secrets", "value", "name", name, "value of "+name); err != nil {
				t.Fatal(err)
			}
		}
		credentials, err := secretsclient.ClientCredentials(secretsclient.Credentials{TokenURL: autheliaOrigin + "/api/oidc/token", ClientID: "reminders", ClientSecret: "dev-reminders-secret-not-for-production", Audience: "entitybase", Scope: "entitybase"}, authClient.Transport)
		if err != nil {
			t.Fatal(err)
		}
		service, err := secretsclient.New(dataURL, credentials, nil)
		if err != nil {
			t.Fatal(err)
		}
		values, err := service.Reveal(ctx, "service_secrets", "value", "name", []string{"own"})
		if err != nil || values["own"] != "value of own" {
			t.Fatalf("own secret: %d values, %v", len(values), err)
		}
		for _, names := range [][]string{{"other"}, {"own", "other"}} {
			if values, err := service.Reveal(ctx, "service_secrets", "value", "name", names); err == nil || len(values) != 0 || !strings.Contains(err.Error(), "403") {
				t.Fatalf("secrets %v: %d values, %v", names, len(values), err)
			}
		}
		// The operator can replace the values without reading them.
		if _, err := operator.Reveal(ctx, "service_secrets", "value", "name", []string{"own"}); err == nil || !strings.Contains(err.Error(), "403") {
			t.Fatalf("operator reveal: %v", err)
		}
	})

	t.Run("dashboard client", func(t *testing.T) {
		request(t, dataClient, http.MethodGet, dataURL+"/app/", "", "", http.StatusOK)
		definition := `{"name":"pages","schema":{"type":"object","properties":{"title":{"type":"string"}}},"rules":{"read":"$auth.roles contains \"editors\"","create":"$auth.roles contains \"editors\""}}`
		request(t, adminClient, http.MethodPost, adminURL+"/_admin/v1/entities", annaToken, definition, http.StatusCreated)
		// luca is an editor: the groups reach the rules through the dashboard token.
		editor := userToken(t, authClient, "luca", "entitybase-dashboard", "http://127.0.0.1:8080/app/", "openid groups profile")
		request(t, dataClient, http.MethodPost, dataURL+"/api/v1/entities/pages", editor, `{"title":"hello"}`, http.StatusCreated)
		request(t, dataClient, http.MethodGet, dataURL+"/api/v1/entities/pages/metadata", editor, "", http.StatusOK)
		request(t, dataClient, http.MethodGet, dataURL+"/api/v1/entities/pages/metadata", annaToken, "", http.StatusForbidden)
	})

	t.Run("admin UI client", func(t *testing.T) {
		resp, err := adminClient.Get(adminURL + "/ui/")
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			closeBody(t, resp)
			t.Fatalf("GET /ui/: got %d, want %d", resp.StatusCode, http.StatusOK)
		}
		closeBody(t, resp)

		resp, err = adminClient.Get(adminURL + "/ui/config.json")
		if err != nil {
			t.Fatal(err)
		}
		var config map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&config); err != nil {
			closeBody(t, resp)
			t.Fatal(err)
		}
		closeBody(t, resp)
		if resp.StatusCode != http.StatusOK || config["client_id"] != "entitybase-admin-ui" {
			t.Fatalf("UI config: status %d, client_id %v", resp.StatusCode, config["client_id"])
		}

		annaAdminToken := userToken(t, authClient, "anna", "entitybase-admin-ui", "http://127.0.0.1:8081/ui/", "openid groups profile")
		lucaAdminToken := userToken(t, authClient, "luca", "entitybase-admin-ui", "http://127.0.0.1:8081/ui/", "openid groups profile")
		request(t, adminClient, http.MethodGet, adminURL+"/_admin/v1/entities", annaAdminToken, "", http.StatusOK)
		request(t, adminClient, http.MethodGet, adminURL+"/_admin/v1/entities", lucaAdminToken, "", http.StatusForbidden)

		form := url.Values{"grant_type": {"authorization_code"}, "client_id": {"entitybase-admin-ui"}, "code": {"invalid"}, "redirect_uri": {"http://127.0.0.1:8081/ui/"}, "code_verifier": {"invalid"}}
		req, err := http.NewRequest(http.MethodPost, autheliaOrigin+"/api/oidc/token", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://127.0.0.1:8081")
		resp, err = authClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		closeBody(t, resp)
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://127.0.0.1:8081" {
			t.Fatalf("token endpoint CORS origin: got %q", got)
		}
	})
}

func developmentKeys(t *testing.T) (certPEM, keyPEM, oidcPEM []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "auth.eb.localhost"},
		DNSNames:              []string{"auth.eb.localhost"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	oidcPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, oidcPEM
}

// trustOnly verifies the development certificate under its real name, whatever address is dialed.
func trustOnly(t *testing.T, certPEM []byte) *tls.Config {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("failed to parse test CA certificate")
	}
	return &tls.Config{RootCAs: pool, ServerName: "auth.eb.localhost", MinVersion: tls.VersionTLS12}
}

func autheliaClient(t *testing.T, mappedPort string, certPEM []byte) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = trustOnly(t, certPEM)
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", mappedPort))
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Jar: jar, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func clientCredentials(t *testing.T, client *http.Client) string {
	t.Helper()
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"entitybase"}, "audience": {"entitybase"}}
	req, err := http.NewRequest(http.MethodPost, autheliaOrigin+"/api/oidc/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("reminders", "dev-reminders-secret-not-for-production")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return tokenFromResponse(t, client, req)
}

func userToken(t *testing.T, client *http.Client, username, clientID, redirectURI, scope string) string {
	t.Helper()
	body := fmt.Sprintf(`{"username":%q,"password":"Dev-Passw0rd!local"}`, username)
	resp := do(t, client, http.MethodPost, autheliaOrigin+"/api/firstfactor", body, "application/json")
	closeBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("firstfactor for %s: got %d", username, resp.StatusCode)
	}

	state := "state-" + username
	verifierBytes := make([]byte, 32)
	if _, err := rand.Read(verifierBytes); err != nil {
		t.Fatal(err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(verifierBytes)
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	values := url.Values{
		"client_id": {clientID}, "response_type": {"code"},
		"redirect_uri": {redirectURI}, "scope": {scope},
		"audience": {"entitybase"}, "state": {state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	resp = do(t, client, http.MethodGet, autheliaOrigin+"/api/oidc/authorization?"+values.Encode(), "", "")
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		body, _ := io.ReadAll(resp.Body)
		closeBody(t, resp)
		t.Fatalf("authorization for %s: got %d: %s", username, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	location, err := url.Parse(resp.Header.Get("Location"))
	closeBody(t, resp)
	if err != nil {
		t.Fatalf("parse authorization redirect: %v", err)
	}
	if location.Query().Get("state") != state || location.Query().Get("code") == "" {
		t.Fatalf("authorization redirect missing matching state or code: %s", location)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {location.Query().Get("code")}, "redirect_uri": {redirectURI}, "code_verifier": {verifier}}
	req, err := http.NewRequest(http.MethodPost, autheliaOrigin+"/api/oidc/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return tokenFromResponse(t, client, req)
}

func tokenFromResponse(t *testing.T, client *http.Client, req *http.Request) string {
	t.Helper()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	var result struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if resp.StatusCode != http.StatusOK || result.AccessToken == "" {
		t.Fatalf("token endpoint: status %d, error %s", resp.StatusCode, result.Error)
	}
	return result.AccessToken
}

func request(t *testing.T, client *http.Client, method, target, token, body string, status int) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status {
		data, _ := io.ReadAll(resp.Body)
		closeBody(t, resp)
		t.Fatalf("%s %s: got %d, want %d: %s", method, target, resp.StatusCode, status, strings.TrimSpace(string(data)))
	}
	closeBody(t, resp)
	return resp
}

func do(t *testing.T, client *http.Client, method, target, body, contentType string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func closeBody(t *testing.T, resp *http.Response) {
	t.Helper()
	if err := resp.Body.Close(); err != nil {
		t.Errorf("close response body: %v", err)
	}
}

func containerURL(t *testing.T, ctx context.Context, c testcontainers.Container, port string) string {
	t.Helper()
	host, err := c.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := c.MappedPort(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + net.JoinHostPort(host, mapped.Port())
}
