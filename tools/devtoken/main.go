// Command devtoken obtains a development access token through Authelia.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const redirectURI = "http://127.0.0.1:47992/callback"

type discovery struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

func main() {
	issuer := flag.String("issuer", "https://auth.entitybase.test:9091", "OIDC issuer URL")
	caFile := flag.String("ca", "", "CA certificate PEM file")
	flag.Parse()
	if err := run(*issuer, *caFile); err != nil {
		log.Fatal(err)
	}
}

func run(issuer, caFile string) error {
	base, err := url.Parse(strings.TrimRight(issuer, "/"))
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return fmt.Errorf("invalid HTTPS issuer %q", issuer)
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return fmt.Errorf("read CA: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return errors.New("CA file contains no certificates")
		}
		tlsConfig.RootCAs = roots
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second}
	defer transport.CloseIdleConnections()

	var endpoints discovery
	if err := getJSON(client, strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration", &endpoints); err != nil {
		return fmt.Errorf("discover issuer: %w", err)
	}
	if endpoints.AuthorizationEndpoint == "" || endpoints.TokenEndpoint == "" {
		return errors.New("issuer discovery is missing an authorization or token endpoint")
	}
	state, err := randomURLToken(32)
	if err != nil {
		return err
	}
	verifier, err := randomURLToken(32)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	listener, err := net.Listen("tcp", "127.0.0.1:47992")
	if err != nil {
		return fmt.Errorf("listen on callback address: %w", err)
	}
	defer func() { _ = listener.Close() }()

	callback := make(chan url.Values, 1)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		select {
		case callback <- r.URL.Query():
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, "Login complete. You can close this tab.\n")
		default:
			http.Error(w, "callback already received", http.StatusConflict)
		}
	})}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	authURL, err := url.Parse(endpoints.AuthorizationEndpoint)
	if err != nil {
		return fmt.Errorf("invalid authorization endpoint: %w", err)
	}
	q := authURL.Query()
	q.Set("client_id", "entitybase-cli")
	q.Set("response_type", "code")
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "openid groups")
	q.Set("audience", "entitybase")
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()
	fmt.Fprintln(os.Stderr, authURL.String())

	timer := time.NewTimer(3 * time.Minute)
	defer timer.Stop()
	var params url.Values
	select {
	case params = <-callback:
	case err := <-serveErr:
		return fmt.Errorf("callback server: %w", err)
	case <-timer.C:
		return errors.New("authorization timed out after 3 minutes")
	}
	if params.Get("state") != state {
		return errors.New("authorization callback state mismatch")
	}
	if oauthErr := params.Get("error"); oauthErr != "" {
		return fmt.Errorf("authorization failed: %s: %s", oauthErr, params.Get("error_description"))
	}
	code := params.Get("code")
	if code == "" {
		return errors.New("authorization callback has no code")
	}
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {"entitybase-cli"}, "code": {code}, "redirect_uri": {redirectURI}, "code_verifier": {verifier}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, endpoints.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("exchange authorization code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var token tokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil {
		return fmt.Errorf("decode token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK || token.AccessToken == "" {
		return fmt.Errorf("token endpoint returned %s: %s %s", resp.Status, token.Error, token.Description)
	}
	_, err = fmt.Fprintln(os.Stdout, token.AccessToken)
	return err
}

func randomURLToken(size int) (string, error) {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random value: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func getJSON(client *http.Client, target string, dst any) error {
	resp, err := client.Get(target)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}
