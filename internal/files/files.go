package files

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound = errors.New("file blob not found")
	ErrTooLarge = errors.New("file blob too large")
	ErrType     = errors.New("file content type not allowed")
)

const bufferSize = 32 * 1024

// Blob describes a stored file.
type Blob struct {
	ID          string
	Size        int64
	SHA256      string
	ContentType string
}

// Store keeps file contents beneath a filesystem root.
type Store struct {
	root *os.Root
}

// Open creates or opens a file store rooted at dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if err := root.MkdirAll("tmp", 0700); err != nil {
		_ = root.Close()
		return nil, err
	}
	return &Store{root: root}, nil
}

// Close closes the store root.
func (s *Store) Close() error { return s.root.Close() }

// Save streams r to a new blob, enforcing maxSize and the allowed content types.
func (s *Store) Save(ctx context.Context, r io.Reader, maxSize int64, types []string) (Blob, error) {
	if err := ctx.Err(); err != nil {
		return Blob{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Blob{}, err
	}
	tmpName := "tmp/" + id.String()
	f, err := s.root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Blob{}, err
	}
	keep := false
	defer func() {
		_ = f.Close()
		if !keep {
			_ = s.root.Remove(tmpName)
		}
	}()

	h := sha256.New()
	buf := make([]byte, bufferSize)
	var size int64
	var sniff []byte
	for {
		if err := ctx.Err(); err != nil {
			return Blob{}, err
		}
		readBuf := buf
		if maxSize >= 0 && size <= maxSize {
			remaining := maxSize - size
			if remaining < int64(len(readBuf)) {
				readBuf = readBuf[:remaining+1]
			}
		}
		n, readErr := r.Read(readBuf)
		if n > 0 {
			if maxSize >= 0 && size+int64(n) > maxSize {
				return Blob{}, ErrTooLarge
			}
			if len(sniff) < 512 {
				want := 512 - len(sniff)
				if want > n {
					want = n
				}
				sniff = append(sniff, readBuf[:want]...)
			}
			if _, err := f.Write(readBuf[:n]); err != nil {
				return Blob{}, err
			}
			_, _ = h.Write(readBuf[:n])
			size += int64(n)
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return Blob{}, readErr
		}
		if n == 0 {
			continue
		}
	}
	contentType, _, err := mime.ParseMediaType(http.DetectContentType(sniff))
	if err != nil {
		return Blob{}, err
	}
	if !allowedType(contentType, types) {
		return Blob{}, ErrType
	}
	if err := ctx.Err(); err != nil {
		return Blob{}, err
	}
	if err := f.Sync(); err != nil {
		return Blob{}, err
	}
	if err := f.Close(); err != nil {
		return Blob{}, err
	}
	shard := id.String()[len(id.String())-2:]
	if err := s.root.MkdirAll(shard, 0700); err != nil {
		return Blob{}, err
	}
	// A new shard is durable only once its parent directory is.
	if err := s.syncDir("."); err != nil {
		return Blob{}, err
	}
	finalName := filepath.Join(shard, id.String())
	if err := s.root.Rename(tmpName, finalName); err != nil {
		return Blob{}, err
	}
	keep = true
	if err := s.root.Chtimes(finalName, time.Now(), time.Now()); err != nil {
		_ = s.root.Remove(finalName)
		return Blob{}, err
	}
	dir, err := s.root.Open(shard)
	if err != nil {
		_ = s.root.Remove(finalName)
		return Blob{}, err
	}
	err = dir.Sync()
	_ = dir.Close()
	if err != nil {
		_ = s.root.Remove(finalName)
		return Blob{}, err
	}
	if err := ctx.Err(); err != nil {
		_ = s.root.Remove(finalName)
		return Blob{}, err
	}
	return Blob{ID: id.String(), Size: size, SHA256: fmt.Sprintf("%x", h.Sum(nil)), ContentType: contentType}, nil
}

func (s *Store) syncDir(name string) error {
	dir, err := s.root.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func allowedType(actual string, types []string) bool {
	if len(types) == 0 {
		return true
	}
	for _, t := range types {
		if t == actual || (strings.HasSuffix(t, "/*") && strings.HasPrefix(actual, strings.TrimSuffix(t, "*"))) {
			return true
		}
	}
	return false
}

func validID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

func canonicalID(id string) string {
	u, _ := uuid.Parse(id)
	return u.String()
}

func blobPath(id string) string {
	id = canonicalID(id)
	return filepath.Join(id[len(id)-2:], id)
}

// Open opens a stored blob for reading and seeking.
func (s *Store) Open(id string) (*os.File, error) {
	if !validID(id) {
		return nil, ErrNotFound
	}
	id = canonicalID(id)
	f, err := s.root.Open(blobPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return f, err
}

// Remove removes a blob. It succeeds when the blob is already absent.
func (s *Store) Remove(id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	id = canonicalID(id)
	err := s.root.Remove(blobPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Sweep removes old blobs not reported by existing, and old temporary files.
func (s *Store) Sweep(ctx context.Context, olderThan time.Time, existing func(context.Context, []string) (map[string]bool, error)) (int, error) {
	removed := 0
	rootDir, err := s.root.Open(".")
	if err != nil {
		return 0, err
	}
	defer func() { _ = rootDir.Close() }()
	var candidates []string
	flush := func() error {
		if len(candidates) == 0 {
			return nil
		}
		known, err := existing(ctx, candidates)
		if err != nil {
			return err
		}
		for _, id := range candidates {
			if known[id] {
				continue
			}
			if err := s.root.Remove(blobPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			removed++
		}
		candidates = candidates[:0]
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		entries, readErr := rootDir.ReadDir(100)
		for _, entry := range entries {
			if !entry.IsDir() || len(entry.Name()) != 2 {
				continue
			}
			shard, err := s.root.Open(entry.Name())
			if err != nil {
				continue
			}
			for {
				if err := ctx.Err(); err != nil {
					_ = shard.Close()
					return removed, err
				}
				files, readErr := shard.ReadDir(100)
				for _, file := range files {
					id := file.Name()
					if !validID(id) || id != canonicalID(id) || id[len(id)-2:] != entry.Name() || file.Type()&os.ModeSymlink != 0 {
						continue
					}
					info, err := s.root.Lstat(blobPath(id))
					if err != nil {
						if errors.Is(err, os.ErrNotExist) {
							continue
						}
						_ = shard.Close()
						return removed, err
					}
					if info.Mode().IsRegular() && info.ModTime().Before(olderThan) {
						candidates = append(candidates, id)
						if len(candidates) == 500 {
							if err := flush(); err != nil {
								_ = shard.Close()
								return removed, err
							}
						}
					}
				}
				if readErr == io.EOF {
					break
				}
				if readErr != nil {
					_ = shard.Close()
					return removed, readErr
				}
			}
			_ = shard.Close()
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return removed, readErr
		}
	}
	if err := flush(); err != nil {
		return removed, err
	}
	tmpDir, err := s.root.Open("tmp")
	if err != nil {
		return removed, err
	}
	defer func() { _ = tmpDir.Close() }()
	for {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		temps, readErr := tmpDir.ReadDir(100)
		for _, entry := range temps {
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			info, err := s.root.Lstat(filepath.Join("tmp", entry.Name()))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return removed, err
			}
			if info.Mode().IsRegular() && info.ModTime().Before(olderThan) {
				if err := s.root.Remove(filepath.Join("tmp", entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
					return removed, err
				}
				removed++
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return removed, readErr
		}
	}
	return removed, nil
}
