package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/files"
	"github.com/sandrolain/entitybase/internal/store"
)

func uploadRequest(t *testing.T, f fixture, blobs *files.Store, user, path, name, content, match string, want int) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte(content))
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	h := api.HandlerWithFiles(1<<20, f.verifier, nil, nil, blobs, 16, f.catalog)
	r := httptest.NewRequest(http.MethodPost, path, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("upload as %s got %d want %d: %s", user, w.Code, want, w.Body.String())
	}
	return w
}

func TestUploadMinFreeChecksBeforeAndAfterWrite(t *testing.T) {
	f := setup(t, true)
	fileDefinition := strings.TrimSuffix(definition, "}") + `,"files":{"attachment":{"types":["text/plain"]}}}`
	f.publish(t, fileDefinition, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location") + "/files/attachment"
	blobs, err := files.Open(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobs.Close() }()
	old := api.AvailableFileSpace
	t.Cleanup(func() { api.AvailableFileSpace = old })
	api.AvailableFileSpace = func(string) (int64, error) { return 10, nil }
	h := api.HandlerWithFilesMinFree(1<<20, f.verifier, nil, nil, blobs, 16, 11, f.catalog)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	p, _ := mw.CreateFormFile("file", "a.txt")
	_, _ = p.Write([]byte("x"))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, path, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusInsufficientStorage {
		t.Fatalf("precheck status=%d body=%s", w.Code, w.Body.String())
	}

	calls := 0
	api.AvailableFileSpace = func(string) (int64, error) {
		calls++
		if calls == 1 {
			return 12, nil
		}
		return 10, nil
	}
	h = api.HandlerWithFilesMinFree(1<<20, f.verifier, nil, nil, blobs, 16, 11, f.catalog)
	body.Reset()
	mw = multipart.NewWriter(&body)
	p, _ = mw.CreateFormFile("file", "a.txt")
	_, _ = p.Write([]byte("x"))
	_ = mw.Close()
	r = httptest.NewRequest(http.MethodPost, path, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusInsufficientStorage || calls != 2 {
		t.Fatalf("postcheck status=%d calls=%d body=%s", w.Code, calls, w.Body.String())
	}
	entries, err := os.ReadDir(blobs.Directory())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != "tmp" && entry.Name() != "orphans" {
			children, err := os.ReadDir(filepath.Join(blobs.Directory(), entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if len(children) != 0 {
				t.Fatalf("blob remains after rejected upload: %s", entry.Name())
			}
		}
	}
}

func TestUploadMinFreeCheckedDuringStreaming(t *testing.T) {
	f := setup(t, true)
	f.publish(t, strings.TrimSuffix(definition, "}")+`,"files":{"attachment":{"types":["text/plain"]}}}`, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location") + "/files/attachment"
	blobs, err := files.Open(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobs.Close() }()
	old := api.AvailableFileSpace
	t.Cleanup(func() { api.AvailableFileSpace = old })
	calls := 0
	api.AvailableFileSpace = func(string) (int64, error) {
		calls++
		if calls == 1 {
			return 64 << 20, nil
		}
		return 0, nil
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	p, _ := mw.CreateFormFile("file", "large.txt")
	_, _ = p.Write(bytes.Repeat([]byte("x"), 9<<20))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, path, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	w := httptest.NewRecorder()
	api.HandlerWithFilesMinFree(16<<20, f.verifier, nil, nil, blobs, 16<<20, 1, f.catalog).ServeHTTP(w, r)
	if w.Code != http.StatusInsufficientStorage || calls < 2 {
		t.Fatalf("status=%d calls=%d body=%s", w.Code, calls, w.Body.String())
	}
	entries, err := os.ReadDir(blobs.Directory())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "tmp" {
			children, err := os.ReadDir(filepath.Join(blobs.Directory(), entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if len(children) != 0 {
				t.Fatalf("temporary files remain: %v", children)
			}
		}
		if len(entry.Name()) == 2 && entry.IsDir() {
			children, err := os.ReadDir(filepath.Join(blobs.Directory(), entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if len(children) != 0 {
				t.Fatalf("blob remains: %s", entry.Name())
			}
		}
	}
}

func TestUploadMinFreeZeroDisablesCheck(t *testing.T) {
	f := setup(t, true)
	fileDefinition := strings.TrimSuffix(definition, "}") + `,"files":{"attachment":{"types":["text/plain"]}}}`
	f.publish(t, fileDefinition, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location") + "/files/attachment"
	blobs, err := files.Open(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobs.Close() }()
	old := api.AvailableFileSpace
	t.Cleanup(func() { api.AvailableFileSpace = old })
	calls := 0
	api.AvailableFileSpace = func(string) (int64, error) { calls++; return 0, nil }
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	p, _ := mw.CreateFormFile("file", "a.txt")
	_, _ = p.Write([]byte("x"))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, path, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	w := httptest.NewRecorder()
	api.HandlerWithFilesMinFree(1<<20, f.verifier, nil, nil, blobs, 16, 0, f.catalog).ServeHTTP(w, r)
	if w.Code != http.StatusCreated || calls != 0 {
		t.Fatalf("status=%d statfs calls=%d body=%s", w.Code, calls, w.Body.String())
	}
}

func TestDeleteFileAfterFieldDeclarationRemoved(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	blobs, err := files.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobs.Close() }()
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	recordID := strings.TrimPrefix(path, base+"/")
	fileID := uuid.NewString()
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		return tx.AddFile(t.Context(), store.File{ID: fileID, Entity: "orders", RecordID: recordID, Field: "legacy", Name: "legacy.txt", ContentType: "text/plain", Size: 1, SHA256: "x"})
	}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodDelete, path+"/files/legacy/"+fileID, nil)
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	r.Header.Set("If-Match", "*")
	w := httptest.NewRecorder()
	api.HandlerWithFiles(1<<20, f.verifier, nil, nil, blobs, 16, f.catalog).ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete undeclared field got %d want 204: %s", w.Code, w.Body.String())
	}
}

func TestFileEndpoints(t *testing.T) {
	f := setup(t, true)
	root := t.TempDir()
	blobs, err := files.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobs.Close() }()
	definitionWithFiles := strings.Replace(definition, `"rules":`, `"files":{"attachment":{"maxSize":"8B","types":["text/plain"]},"gallery":{"multiple":true,"maxSize":"16B"}},"trash":{},"rules":`, 1)
	f.publish(t, definitionWithFiles, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	uploadPath := path + "/files/attachment"
	first := uploadRequest(t, f, blobs, "owner", uploadPath, "../a.txt", "one", `"1"`, 201)
	var oversized bytes.Buffer
	oversizedWriter := multipart.NewWriter(&oversized)
	oversizedPart, err := oversizedWriter.CreateFormFile("file", "trailing.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = oversizedPart.Write([]byte("small"))
	if err := oversizedWriter.Close(); err != nil {
		t.Fatal(err)
	}
	oversized.Write(bytes.Repeat([]byte("x"), (1<<20)+1))
	oversizedRequest := httptest.NewRequest(http.MethodPost, uploadPath, &oversized)
	oversizedRequest.Header.Set("Content-Type", oversizedWriter.FormDataContentType())
	oversizedRequest.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	oversizedRequest.Header.Set("If-Match", `"2"`)
	oversizedResponse := httptest.NewRecorder()
	api.HandlerWithFiles(1<<20, f.verifier, nil, nil, blobs, 16, f.catalog).ServeHTTP(oversizedResponse, oversizedRequest)
	if oversizedResponse.Code != 413 {
		t.Fatalf("trailing body got %d want 413: %s", oversizedResponse.Code, oversizedResponse.Body.String())
	}
	if first.Header().Get("ETag") != `"2"` {
		t.Fatal(first.Header())
	}
	var meta struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &meta); err != nil || meta.ID == "" || meta.Name != "a.txt" {
		t.Fatalf("metadata: %s (%v)", first.Body, err)
	}
	uploadRequest(t, f, blobs, "other", uploadPath, "x.txt", "x", `"2"`, 404)
	uploadRequest(t, f, blobs, "otherTenant", uploadPath, "x.txt", "x", `"2"`, 404)
	for _, user := range []string{"other", "otherTenant"} {
		f.req(t, f.data, user, "GET", path+"/files", "", "", 404)
	}
	f.req(t, f.data, "owner", "GET", path+"/files", "", "", 200)
	get := httptest.NewRequest("GET", path+"/files/attachment/"+meta.ID, nil)
	get.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	get.Header.Set("Range", "bytes=1-2")
	gw := httptest.NewRecorder()
	api.HandlerWithFiles(1<<20, f.verifier, nil, nil, blobs, 16, f.catalog).ServeHTTP(gw, get)
	if gw.Code != 206 || gw.Body.String() != "ne" || gw.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(gw.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("range response: %d %q %v", gw.Code, gw.Body.String(), gw.Header())
	}
	uploadRequest(t, f, blobs, "owner", uploadPath, "b.txt", "two", `"2"`, 201)
	if old, err := blobs.Open(meta.ID); err != nil {
		t.Fatalf("replaced blob missing during grace period: %v", err)
	} else {
		_ = old.Close()
	}
	if _, err := blobs.Sweep(context.Background(), time.Now().Add(-24*time.Hour), f.db.ExistingFiles); err != nil {
		t.Fatalf("cleanup after replacement: %v", err)
	}
	if old, err := blobs.Open(meta.ID); err != nil {
		t.Fatalf("cleanup removed replaced blob during grace period: %v", err)
	} else {
		_ = old.Close()
	}
	current := f.req(t, f.data, "owner", "GET", path, "", "", 200).Header().Get("ETag")
	uploadRequest(t, f, blobs, "owner", uploadPath, "bad.txt", "three", `"1"`, 412)
	uploadRequest(t, f, blobs, "owner", uploadPath, "large.txt", "0123456789", current, 413)
	uploadRequest(t, f, blobs, "owner", uploadPath, "wrong.bin", "\x00\x01", current, 415)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if ent.Name() == "tmp" {
			tmp, _ := os.ReadDir(filepath.Join(root, "tmp"))
			if len(tmp) != 0 {
				t.Fatalf("temporary blobs remain: %v", tmp)
			}
		}
	}
	blobCount := 0
	for _, ent := range entries {
		if ent.IsDir() && len(ent.Name()) == 2 {
			shard, readErr := os.ReadDir(filepath.Join(root, ent.Name()))
			if readErr != nil {
				t.Fatal(readErr)
			}
			blobCount += len(shard)
		}
	}
	if blobCount != 2 {
		t.Fatalf("found %d blobs after failed uploads and replacement, want old and new", blobCount)
	}

	gallery := path + "/files/gallery"
	for i := 0; i < 100; i++ {
		uploadRequest(t, f, blobs, "owner", gallery, "g.txt", "g", "", 201)
	}
	uploadRequest(t, f, blobs, "owner", gallery, "g.txt", "g", "", 409)
	filesList := f.req(t, f.data, "owner", "GET", path+"/files", "", "", 200)
	var listing struct {
		Items []struct{ ID, Field string } `json:"items"`
	}
	if err := json.Unmarshal(filesList.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Items) != 101 {
		t.Fatalf("got %d files", len(listing.Items))
	}
	fileID := ""
	for _, item := range listing.Items {
		if item.Field == "gallery" {
			fileID = item.ID
			break
		}
	}
	if fileID == "" {
		t.Fatal("gallery file missing")
	}
	deleteFile := func(want int) {
		r := httptest.NewRequest(http.MethodDelete, path+"/files/gallery/"+fileID, nil)
		r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
		r.Header.Set("If-Match", "*")
		w := httptest.NewRecorder()
		api.HandlerWithFiles(1<<20, f.verifier, nil, nil, blobs, 16, f.catalog).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("delete file got %d want %d: %s", w.Code, want, w.Body.String())
		}
	}
	deleteFile(204)
	if body, err := blobs.Open(fileID); err != nil {
		t.Fatalf("removed blob missing during grace period: %v", err)
	} else {
		_ = body.Close()
	}
	if _, err := blobs.Sweep(context.Background(), time.Now().Add(-24*time.Hour), f.db.ExistingFiles); err != nil {
		t.Fatalf("cleanup after removal: %v", err)
	}
	if body, err := blobs.Open(fileID); err != nil {
		t.Fatalf("cleanup removed deleted blob during grace period: %v", err)
	} else {
		_ = body.Close()
	}
	deleteFile(404)
	f.req(t, f.data, "owner", "POST", path+"/other/attachment", "{}", "", 404)
	// Restore dispatch shares the POST pattern with upload routes.
	f.req(t, f.data, "owner", "DELETE", path, "", "", 204)
	trash := f.req(t, f.data, "owner", "GET", base+"/trash", "", "", 200)
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(trash.Body.Bytes(), &page); err != nil || len(page.Items) != 1 {
		t.Fatalf("trash: %s (%v)", trash.Body, err)
	}
	f.req(t, f.data, "owner", "POST", base+"/trash/"+page.Items[0].ID+"/restore", "", "", 200)
}
