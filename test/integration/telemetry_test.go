//go:build integration

package integration

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestOTLPCollectorIntegration(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Set(jwk.KeyIDKey, "telemetry-test"); err != nil {
		t.Fatal(err)
	}
	keySet := jwk.NewSet()
	if err := keySet.AddKey(key); err != nil {
		t.Fatal(err)
	}
	jwks, err := json.Marshal(keySet)
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://telemetry-issuer.example"
	makeToken := func(subject, role string) string {
		t.Helper()
		claims := map[string]any{"iss": issuer, "aud": "entitybase", "exp": time.Now().Add(time.Hour).Unix(), "sub": subject, "roles": []string{role}}
		payload, err := json.Marshal(claims)
		if err != nil {
			t.Fatal(err)
		}
		headers := jws.NewHeaders()
		if err := headers.Set(jws.KeyIDKey, "telemetry-test"); err != nil {
			t.Fatal(err)
		}
		signed, err := jws.Sign(payload, jws.WithKey(jwa.EdDSA(), priv, jws.WithProtectedHeaders(headers)))
		if err != nil {
			t.Fatal(err)
		}
		return string(signed)
	}
	adminToken := makeToken("telemetry-admin", "admin")
	readerToken := makeToken("telemetry-reader", "reader")

	nw, err := network.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := nw.Remove(ctx); err != nil {
			t.Errorf("remove test network: %v", err)
		}
	})

	collectorConfig := `receivers:
  otlp:
    protocols:
      grpc:
        endpoint: 0.0.0.0:4317
exporters:
  debug:
    verbosity: detailed
service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [debug]
    metrics:
      receivers: [otlp]
      exporters: [debug]
    logs:
      receivers: [otlp]
      exporters: [debug]
`
	collector, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "otel/opentelemetry-collector:0.120.0",
			Cmd:          []string{"--config=/etc/otelcol/config.yaml"},
			ExposedPorts: []string{"4317/tcp"},
			Networks:     []string{nw.Name},
			NetworkAliases: map[string][]string{
				nw.Name: {"otel-collector"},
			},
			Files:      []testcontainers.ContainerFile{{Reader: strings.NewReader(collectorConfig), ContainerFilePath: "/etc/otelcol/config.yaml", FileMode: 0644}},
			WaitingFor: wait.ForListeningPort("4317/tcp").WithStartupTimeout(60 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := collector.Terminate(ctx); err != nil {
			t.Errorf("terminate collector: %v", err)
		}
	})

	entitybase, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			FromDockerfile: testcontainers.FromDockerfile{Context: "../..", Dockerfile: "Dockerfile"},
			ExposedPorts:   []string{"8080/tcp", "8081/tcp"},
			Networks:       []string{nw.Name},
			Env: map[string]string{
				"ENTITYBASE_ADMIN_ADDRESS":           "0.0.0.0:8081",
				"ENTITYBASE_AUTH_ISSUER":             issuer,
				"ENTITYBASE_AUTH_AUDIENCE":           "entitybase",
				"ENTITYBASE_AUTH_ADMIN_ROLE":         "admin",
				"ENTITYBASE_AUTH_JWKS_FILE":          "/jwks.json",
				"ENTITYBASE_TELEMETRY_OTLP_ENDPOINT": "otel-collector:4317",
				"ENTITYBASE_TELEMETRY_INSECURE":      "true",
			},
			Files:      []testcontainers.ContainerFile{{Reader: strings.NewReader(string(jwks)), ContainerFilePath: "/jwks.json", FileMode: 0644}},
			WaitingFor: wait.ForHTTP("/healthz").WithPort("8080/tcp").WithStatusCodeMatcher(func(status int) bool { return status == http.StatusNoContent }).WithStartupTimeout(120 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		if entitybase != nil {
			_ = entitybase.Terminate(ctx)
		}
		t.Fatal(err)
	}
	defer func() {
		if err := entitybase.Terminate(ctx); err != nil {
			t.Errorf("terminate Entitybase: %v", err)
		}
	}()

	dataURL := containerURL(t, ctx, entitybase, "8080/tcp")
	adminURL := containerURL(t, ctx, entitybase, "8081/tcp")
	client := &http.Client{Timeout: 15 * time.Second}
	request := func(method, url, body, token string, want int) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			t.Fatalf("%s %s: status %d, want %d: %s", method, url, resp.StatusCode, want, b)
		}
		return resp
	}
	createEntity := func(name, rules string) {
		t.Helper()
		definition := fmt.Sprintf(`{"name":%q,"schema":{"type":"object","properties":{"text":{"type":"string"}}}%s}`, name, rules)
		resp := request(http.MethodPost, adminURL+"/_admin/v1/entities", definition, adminToken, http.StatusCreated)
		_ = resp.Body.Close()
	}
	createEntity("telemetry_records", `,"rules":{"create":"public","read":"public"}`)
	createEntity("telemetry_denied", "")

	const recordSecret = "record-body-secret-do-not-export"
	resp := request(http.MethodPost, dataURL+"/api/v1/entities/telemetry_records", `{"text":"`+recordSecret+`"}`, readerToken, http.StatusCreated)
	_ = resp.Body.Close()
	resp = request(http.MethodGet, dataURL+"/api/v1/entities/telemetry_records", "", readerToken, http.StatusOK)
	_ = resp.Body.Close()
	resp = request(http.MethodGet, dataURL+"/api/v1/entities/telemetry_denied", "", readerToken, http.StatusForbidden)
	_ = resp.Body.Close()

	if err := entitybase.Stop(ctx, nil); err != nil {
		t.Fatalf("stop Entitybase and flush telemetry: %v", err)
	}
	// Give the collector's debug exporter a moment to write the flushed batches.
	var output string
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		logs, err := collector.Logs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b, readErr := io.ReadAll(logs)
		_ = logs.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		output = string(b)
		if strings.Contains(output, "entitybase.query.duration") && strings.Contains(output, "Span #") {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !strings.Contains(output, "entitybase.query.duration") {
		t.Errorf("collector logs do not contain entitybase.query.duration metric")
	}
	if !strings.Contains(output, "entitybase.access.denied") {
		t.Errorf("collector logs do not contain entitybase.access.denied metric")
	}
	if !strings.Contains(output, "Span #") {
		t.Errorf("collector logs do not contain exported traces")
	}
	for _, secret := range []string{adminToken, readerToken, recordSecret} {
		if strings.Contains(output, secret) {
			t.Errorf("collector logs contain a sensitive value")
		}
	}
}
