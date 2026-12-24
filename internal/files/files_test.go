package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, filepath.Join(dir, "blobs")
}

func TestSaveOpenRemove(t *testing.T) {
	s, root := newTestStore(t)
	data := []byte("hello file store")
	b, err := s.Save(context.Background(), bytes.NewReader(data), int64(len(data)), []string{"text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if b.Size != int64(len(data)) || b.ContentType != "text/plain" || len(b.SHA256) != 64 {
		t.Fatalf("unexpected blob: %+v", b)
	}
	if len(b.ID) != 36 || !validID(b.ID) {
		t.Fatalf("invalid UUIDv7 ID %q", b.ID)
	}
	if _, err := os.Stat(filepath.Join(root, b.ID[len(b.ID)-2:], b.ID)); err != nil {
		t.Fatal(err)
	}
	f, err := s.Open(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(6, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(rest) != "file store" {
		t.Fatalf("read = %q, %v", rest, err)
	}
	if err := s.Remove(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(b.ID); err != nil {
		t.Fatalf("idempotent remove: %v", err)
	}
	if _, err := s.Open(b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open missing = %v", err)
	}
}

func TestSaveRejectsSizeTypeAndCanceledContext(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		data  string
		max   int64
		types []string
		want  error
	}{
		{"too large", context.Background(), "abcdef", 5, nil, ErrTooLarge},
		{"wrong type", context.Background(), "abcdef", 20, []string{"image/*"}, ErrType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, root := newTestStore(t)
			if _, err := s.Save(tc.ctx, strings.NewReader(tc.data), tc.max, tc.types); !errors.Is(err, tc.want) {
				t.Fatalf("Save error = %v, want %v", err, tc.want)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Name() != "tmp" {
					t.Fatalf("unexpected file after failure: %s", e.Name())
				}
			}
			temps, err := os.ReadDir(filepath.Join(root, "tmp"))
			if err != nil || len(temps) != 0 {
				t.Fatalf("temporary files remain: %v, %v", temps, err)
			}
		})
	}
	s, root := newTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Save(ctx, strings.NewReader("x"), 5, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Save canceled = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary files remain: %v, %v", entries, err)
	}
}

func TestSaveTypeWildcardAndUnrestricted(t *testing.T) {
	s, _ := newTestStore(t)
	for _, types := range [][]string{{"text/*"}, nil} {
		if _, err := s.Save(context.Background(), strings.NewReader("plain text"), 100, types); err != nil {
			t.Fatalf("Save types %v: %v", types, err)
		}
	}
}

type failingReader struct{ sent bool }

func (r *failingReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, []byte("half")), nil
	}
	return 0, errors.New("reader failed")
}

func TestSaveReaderFailureCleansUp(t *testing.T) {
	s, root := newTestStore(t)
	_, err := s.Save(context.Background(), &failingReader{}, 100, nil)
	if err == nil || err.Error() != "reader failed" {
		t.Fatalf("Save error = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary files remain: %v, %v", entries, err)
	}
}

func TestOpenAndRemoveRejectNonUUID(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Open("../../outside"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open invalid = %v", err)
	}
	if err := s.Remove("not-an-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Remove invalid = %v", err)
	}
}

func TestSweep(t *testing.T) {
	s, root := newTestStore(t)
	old := time.Now().Add(-48 * time.Hour)
	var ids []string
	for i := 0; i < 3; i++ {
		b, err := s.Save(context.Background(), strings.NewReader("sweep me"), 100, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, b.ID)
		if err := os.Chtimes(filepath.Join(root, blobPath(b.ID)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	keep, err := s.Save(context.Background(), strings.NewReader("keep me"), 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	tempPath := filepath.Join(root, "tmp", "old-temp")
	if err := os.WriteFile(tempPath, []byte("tmp"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tempPath, old, old); err != nil {
		t.Fatal(err)
	}
	calls := 0
	removed, err := s.Sweep(context.Background(), time.Now().Add(-time.Hour), func(_ context.Context, batch []string) (map[string]bool, error) {
		calls++
		if len(batch) > 500 {
			t.Fatalf("oversized batch: %d", len(batch))
		}
		return map[string]bool{ids[1]: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if removed != 3 || calls != 1 {
		t.Fatalf("Sweep removed=%d calls=%d", removed, calls)
	}
	if _, err := s.Open(ids[1]); err != nil {
		t.Fatalf("known blob removed: %v", err)
	}
	if _, err := s.Open(keep.ID); err != nil {
		t.Fatalf("new blob removed: %v", err)
	}
	if _, err := os.Stat(tempPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old temp remains: %v", err)
	}
}

func TestSweepExistingErrorKeepsBlock(t *testing.T) {
	s, root := newTestStore(t)
	b, err := s.Save(context.Background(), strings.NewReader("keep on failure"), 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, blobPath(b.ID)), old, old); err != nil {
		t.Fatal(err)
	}
	want := errors.New("lookup failed")
	removed, err := s.Sweep(context.Background(), time.Now().Add(-time.Hour), func(context.Context, []string) (map[string]bool, error) { return nil, want })
	if !errors.Is(err, want) || removed != 0 {
		t.Fatalf("Sweep = %d, %v", removed, err)
	}
	if _, err := s.Open(b.ID); err != nil {
		t.Fatalf("blob removed after lookup error: %v", err)
	}
}

func TestSweepBatchesAt500(t *testing.T) {
	s, root := newTestStore(t)
	old := time.Now().Add(-24 * time.Hour)
	for i := 0; i < 501; i++ {
		b, err := s.Save(context.Background(), strings.NewReader("x"), 2, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(root, blobPath(b.ID)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	var sizes []int
	removed, err := s.Sweep(context.Background(), time.Now().Add(-time.Hour), func(_ context.Context, ids []string) (map[string]bool, error) {
		sizes = append(sizes, len(ids))
		return map[string]bool{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if removed != 501 || len(sizes) != 2 || sizes[0] != 500 || sizes[1] != 1 {
		t.Fatalf("removed=%d batches=%v", removed, sizes)
	}
}
