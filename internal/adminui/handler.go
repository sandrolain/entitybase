package adminui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/httpx"
)

// NewHandler creates the public static handler of the admin console, served under /ui/.
func NewHandler(assets fs.FS, ui config.UIConfig, authCfg config.AuthConfig) (http.Handler, error) {
	values, connectOrigin, err := publicValues(authCfg, oidcSettings{
		clientID: ui.ClientID, authorizationURL: ui.AuthorizationURL, tokenURL: ui.TokenURL,
		scopes: ui.Scopes, audienceParameter: ui.AudienceParameter,
	}, ui.TokenOrigin)
	if err != nil {
		return nil, err
	}
	values["writes"] = ui.Writes
	return newStaticHandler(assets, staticApp{label: "UI", prefix: "/ui", values: values, connectOrigin: connectOrigin})
}

// NewDashboardHandler creates the public static handler of the content dashboard, served
// under /app/. Its page may show blob: images; it has no writes switch.
func NewDashboardHandler(assets fs.FS, dashboard config.DashboardConfig, authCfg config.AuthConfig) (http.Handler, error) {
	values, connectOrigin, err := publicValues(authCfg, oidcSettings{
		clientID: dashboard.ClientID, authorizationURL: dashboard.AuthorizationURL, tokenURL: dashboard.TokenURL,
		scopes: dashboard.Scopes, audienceParameter: dashboard.AudienceParameter,
	}, dashboard.TokenOrigin)
	if err != nil {
		return nil, err
	}
	return newStaticHandler(assets, staticApp{label: "dashboard", prefix: "/app", imgSrc: "blob:", values: values, connectOrigin: connectOrigin})
}

// oidcSettings are the login settings of a static app, as its config.json publishes them.
type oidcSettings struct {
	clientID, authorizationURL, tokenURL, audienceParameter string
	scopes                                                  []string
}

// publicValues returns the config.json values shared by the static apps and the token
// origin for connect-src. The origin is empty when authentication is disabled.
func publicValues(authCfg config.AuthConfig, login oidcSettings, tokenOrigin func() (string, error)) (map[string]any, string, error) {
	values := map[string]any{"auth_disabled": authCfg.Disabled}
	if authCfg.Disabled {
		return values, "", nil
	}
	connectOrigin, err := tokenOrigin()
	if err != nil {
		return nil, "", err
	}
	values["issuer"] = authCfg.Issuer
	values["client_id"] = login.clientID
	values["authorization_url"] = login.authorizationURL
	values["token_url"] = login.tokenURL
	values["scopes"] = login.scopes
	values["audience"] = authCfg.Audience
	values["audience_parameter"] = login.audienceParameter
	return values, connectOrigin, nil
}

// staticApp describes one static app served under a URL prefix.
type staticApp struct {
	label         string         // names the app in errors: "UI" or "dashboard"
	prefix        string         // "/ui" or "/app", without the trailing slash
	imgSrc        string         // extra img-src sources beyond 'self'
	values        map[string]any // served as config.json
	connectOrigin string         // token endpoint origin for connect-src, if any
}

func newStaticHandler(assets fs.FS, app staticApp) (http.Handler, error) {
	configJSON, err := json.Marshal(app.values)
	if err != nil {
		return nil, err
	}
	files := make(map[string]cachedFile)
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("read %s index: %w", app.label, err)
	}
	files[app.prefix+"/"] = newCachedFile("index.html", index)
	if info, statErr := fs.Stat(assets, "licenses.txt"); statErr == nil && info.Mode().IsRegular() {
		licenses, readErr := fs.ReadFile(assets, "licenses.txt")
		if readErr != nil {
			return nil, fmt.Errorf("read %s licenses: %w", app.label, readErr)
		}
		files[app.prefix+"/licenses.txt"] = newCachedFile("licenses.txt", licenses)
	} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return nil, fmt.Errorf("stat %s licenses: %w", app.label, statErr)
	}
	err = fs.WalkDir(assets, "assets", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Base(name) == ".gitkeep" {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		body, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		files[app.prefix+"/"+name] = newCachedFile(name, body)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read %s assets: %w", app.label, err)
	}
	img := "img-src 'self'"
	if app.imgSrc != "" {
		img += " " + app.imgSrc
	}
	csp := "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; " + img + "; connect-src 'self'"
	if app.connectOrigin != "" {
		csp += " " + app.connectOrigin
	}
	csp += "; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'"
	configPath := app.prefix + "/config.json"

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setHeaders := func() {
			w.Header().Set("Content-Security-Policy", csp)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		}
		setHeaders()
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			httpx.WriteProblem(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if r.URL.Path == app.prefix {
			http.Redirect(w, r, app.prefix+"/", http.StatusPermanentRedirect)
			return
		}
		if r.URL.Path == configPath {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(configJSON)
			}
			return
		}
		if r.URL.RawPath != "" {
			httpx.WriteProblem(w, http.StatusNotFound, "not found")
			return
		}
		file, ok := files[r.URL.Path]
		if !ok {
			httpx.WriteProblem(w, http.StatusNotFound, "not found")
			return
		}
		w.Header().Set("Cache-Control", file.cache)
		w.Header().Set("ETag", file.etag)
		w.Header().Set("Content-Type", file.contentType)
		http.ServeContent(w, r, file.name, time.Time{}, bytes.NewReader(file.body))
	}), nil
}

type cachedFile struct {
	name, etag, contentType, cache string
	body                           []byte
}

func newCachedFile(name string, body []byte) cachedFile {
	hash := sha256.Sum256(body)
	cache := "public, max-age=31536000, immutable"
	if name == "index.html" || name == "licenses.txt" {
		cache = "no-cache"
	}
	return cachedFile{name: name, body: body, etag: `"` + hex.EncodeToString(hash[:]) + `"`, contentType: contentType(name), cache: cache}
}

func contentType(name string) string {
	ext := ""
	if i := strings.LastIndex(name, "."); i >= 0 {
		ext = strings.ToLower(name[i:])
	}
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".woff2":
		return "font/woff2"
	default:
		return "application/octet-stream"
	}
}
