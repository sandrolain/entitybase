//go:build integration

package integration

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestContainerImage(t *testing.T) {
	ctx := context.Background()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwks := fmt.Sprintf(`{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"test","x":"%s"}]}`, base64.RawURLEncoding.EncodeToString(pub))
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			FromDockerfile: testcontainers.FromDockerfile{Context: "../..", Dockerfile: "Dockerfile"},
			ExposedPorts:   []string{"8080/tcp", "8081/tcp"},
			Env: map[string]string{
				"ENTITYBASE_ADMIN_ADDRESS":   "0.0.0.0:8081",
				"ENTITYBASE_AUTH_ISSUER":     "https://issuer.example",
				"ENTITYBASE_AUTH_AUDIENCE":   "entitybase",
				"ENTITYBASE_AUTH_ADMIN_ROLE": "admin",
				"ENTITYBASE_AUTH_JWKS_FILE":  "/jwks.json",
			},
			Files:      []testcontainers.ContainerFile{{Reader: strings.NewReader(jwks), ContainerFilePath: "/jwks.json", FileMode: 0644}},
			WaitingFor: wait.ForHTTP("/healthz").WithPort("8080/tcp").WithStatusCodeMatcher(func(status int) bool { return status == http.StatusNoContent }).WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := container.Terminate(ctx); err != nil {
			t.Errorf("terminate container: %v", err)
		}
	}()

	check := func(port, path string, status int, contentType string) *http.Response {
		t.Helper()
		host, err := container.Host(ctx)
		if err != nil {
			t.Fatal(err)
		}
		mapped, err := container.MappedPort(ctx, port)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.Get("http://" + host + ":" + mapped.Port() + path)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Errorf("%s: status %d, want %d", path, resp.StatusCode, status)
		}
		if contentType != "" && !strings.HasPrefix(resp.Header.Get("Content-Type"), contentType) {
			t.Errorf("%s: content type %q", path, resp.Header.Get("Content-Type"))
		}
		return resp
	}
	for _, target := range []struct{ port, path string }{{"8080/tcp", "/healthz"}, {"8080/tcp", "/readyz"}, {"8081/tcp", "/healthz"}, {"8081/tcp", "/readyz"}} {
		resp := check(target.port, target.path, http.StatusNoContent, "")
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}
	resp := check("8080/tcp", "/missing", http.StatusNotFound, "application/problem+json")
	body, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	var problem map[string]any
	if err := json.Unmarshal(body, &problem); err != nil {
		t.Errorf("invalid problem JSON: %v", err)
	}
	if err := container.Stop(ctx, nil); err != nil {
		t.Fatalf("stop container: %v", err)
	}
	state, err := container.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.ExitCode != 0 {
		t.Errorf("container exit code = %d, want 0", state.ExitCode)
	}
}
