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

// NewHandler creates the public static UI handler.
func NewHandler(assets fs.FS, ui config.UIConfig, authCfg config.AuthConfig) (http.Handler, error) {
	connectOrigin := ""
	if !authCfg.Disabled {
		var err error
		connectOrigin, err = ui.TokenOrigin()
		if err != nil {
			return nil, err
		}
	}

	values := map[string]any{"auth_disabled": authCfg.Disabled, "writes": ui.Writes}
	if !authCfg.Disabled {
		values["issuer"] = authCfg.Issuer
		values["client_id"] = ui.ClientID
		values["authorization_url"] = ui.AuthorizationURL
		values["token_url"] = ui.TokenURL
		values["scopes"] = ui.Scopes
		values["audience"] = authCfg.Audience
		values["audience_parameter"] = ui.AudienceParameter
	}
	configJSON, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	files := make(map[string]cachedFile)
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("read UI index: %w", err)
	}
	files["/ui/"] = newCachedFile("index.html", index)
	if info, statErr := fs.Stat(assets, "licenses.txt"); statErr == nil && info.Mode().IsRegular() {
		licenses, readErr := fs.ReadFile(assets, "licenses.txt")
		if readErr != nil {
			return nil, fmt.Errorf("read UI licenses: %w", readErr)
		}
		files["/ui/licenses.txt"] = newCachedFile("licenses.txt", licenses)
	} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return nil, fmt.Errorf("stat UI licenses: %w", statErr)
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
		files["/ui/"+name] = newCachedFile(name, body)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read UI assets: %w", err)
	}
	csp := "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; connect-src 'self'"
	if connectOrigin != "" {
		csp += " " + connectOrigin
	}
	csp += "; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'"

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
		if r.URL.Path == "/ui" {
			http.Redirect(w, r, "/ui/", http.StatusPermanentRedirect)
			return
		}
		if r.URL.Path == "/ui/config.json" {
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
