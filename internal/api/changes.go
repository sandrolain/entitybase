package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"

	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store"
)

type changesCursor struct {
	Since       int64
	W           int64
	After       store.ChangePosition
	Incremental bool
	Fingerprint [sha256.Size]byte
}

type feedChange struct {
	Op     string  `json:"op"`
	Key    string  `json:"key"`
	Record *Record `json:"record,omitempty"`
}

type changesResponse struct {
	Changes []feedChange `json:"changes"`
	Cursor  string       `json:"cursor"`
	More    bool         `json:"more"`
}

func (s service) changes(tenantClaim string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		response, err := s.readChanges(w, r, tenantClaim)
		if err != nil {
			httpx.Error(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusOK, response)
	}
}

func (s service) readChanges(w http.ResponseWriter, r *http.Request, tenantClaim string) (response changesResponse, err error) {
	ctx := r.Context()
	name := r.PathValue("entity")
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return response, httpx.Fail(http.StatusBadRequest, "Invalid query")
	}
	tokens, continuing := params["since"]
	if continuing && len(tokens) != 1 {
		return response, store.ErrInvalidCursor
	}
	limit, err := readLimit(params)
	if err != nil {
		return response, err
	}
	err = s.c.Store.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		state, err := view.GetSyncState(ctx)
		if err != nil {
			return err
		}
		box, err := cursorCipher(state.HMACSecret)
		if err != nil {
			return err
		}
		var cursor changesCursor
		if continuing {
			cursor, err = openChangesCursor(box, name, tokens[0])
			if err != nil {
				return err
			}
		}

		version, err := view.GetEntity(ctx, name)
		if err != nil {
			return err
		}
		if version.Status != "active" {
			return httpx.Fail(http.StatusConflict, "Entity disabled")
		}
		root, err := catalog.Compile(version)
		if err != nil {
			return err
		}
		root.Schema = s.c.Schema(root.Entity)
		id, present := auth.FromContext(ctx)
		fingerprint, err := syncFingerprint(ctx, view, root, id, present, tenantClaim)
		if err != nil {
			return err
		}
		if continuing && cursor.Fingerprint != fingerprint {
			return store.ErrGone
		}
		restriction, allowed := access(r, root, "read")
		if !allowed {
			return s.denied(w, r)
		}
		tenant := ""
		if root.Schema.TenantScoped {
			tenant = id.Tenant
		}
		page, err := view.ListChanges(ctx, store.ChangesQuery{
			Schema: root.Schema, Access: restriction, Tenant: tenant, Limit: limit,
			Since: cursor.Since, W: cursor.W, After: cursor.After, Incremental: cursor.Incremental,
		})
		if err != nil {
			return err
		}
		response, err = renderChanges(root, page, state.HMACSecret)
		if err != nil {
			return err
		}

		cursor.Fingerprint = fingerprint
		if page.More {
			cursor.W = page.W
			cursor.After = page.Changes[len(page.Changes)-1].ChangePosition
		} else {
			cursor = changesCursor{Since: page.W, Incremental: true, Fingerprint: fingerprint}
		}
		payload, err := json.Marshal(cursor)
		if err != nil {
			return err
		}
		response.Cursor = base64.RawURLEncoding.EncodeToString(box.Seal(nil, nil, payload, []byte(name)))
		return nil
	})
	return response, err
}

func renderChanges(root catalog.Entry, page store.ChangesPage, secret [32]byte) (changesResponse, error) {
	response := changesResponse{Changes: make([]feedChange, 0, len(page.Changes)), More: page.More}
	for _, change := range page.Changes {
		mac := hmac.New(sha256.New, secret[:])
		_, _ = mac.Write([]byte(root.Version.Name + change.ID))
		item := feedChange{Op: "remove", Key: base64.RawURLEncoding.EncodeToString(mac.Sum(nil))}
		if change.Record != nil {
			record, err := Render(root, *change.Record)
			if err != nil {
				return changesResponse{}, err
			}
			item.Op, item.Record = "upsert", &record
		}
		response.Changes = append(response.Changes, item)
	}
	return response, nil
}

func syncFingerprint(ctx context.Context, view store.ReadSnapshot, root catalog.Entry, id auth.Identity, present bool, tenantClaim string) ([sha256.Size]byte, error) {
	versions := map[string]int{root.Version.Name: root.Version.Version}
	for target := range root.Entity.RuleTargets() {
		if _, ok := versions[target.Entity]; ok {
			continue
		}
		version, err := view.GetEntity(ctx, target.Entity)
		if err != nil {
			return [sha256.Size]byte{}, err
		}
		versions[target.Entity] = version.Version
	}
	roles := slices.Clone(id.Roles)
	slices.Sort(roles)
	payload, err := json.Marshal([]any{versions, id.Subject, roles, id.Tenant, present,
		tenantClaim, root.Schema.TenantScoped, auth.Disabled(ctx)})
	return sha256.Sum256(payload), err
}

func cursorCipher(secret [32]byte) (cipher.AEAD, error) {
	// Use a purpose-specific key. The encrypted position may contain a hidden ID.
	mac := hmac.New(sha256.New, secret[:])
	_, _ = mac.Write([]byte("entitybase:changes-cursor:v1"))
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func openChangesCursor(box cipher.AEAD, name, token string) (changesCursor, error) {
	var cursor changesCursor
	if len(token) > 2048 || token == "" {
		return cursor, store.ErrInvalidCursor
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(sealed) <= box.Overhead() || base64.RawURLEncoding.EncodeToString(sealed) != token {
		return cursor, store.ErrInvalidCursor
	}
	payload, err := box.Open(nil, nil, sealed, []byte(name))
	if err != nil {
		return cursor, store.ErrGone
	}
	if json.Unmarshal(payload, &cursor) != nil {
		return changesCursor{}, store.ErrInvalidCursor
	}
	return cursor, nil
}
