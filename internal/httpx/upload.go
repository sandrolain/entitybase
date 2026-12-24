package httpx

import (
	"errors"
	"io"
	"net/http"
	"time"
)

// ExtendingReader refreshes connection read and write deadlines before each read.
func ExtendingReader(w http.ResponseWriter, r io.Reader, idle time.Duration) io.Reader {
	return extendingReader{w: w, r: r, idle: idle}
}

type extendingReader struct {
	w    http.ResponseWriter
	r    io.Reader
	idle time.Duration
}

func (r extendingReader) Read(p []byte) (int, error) {
	if err := extendDeadlines(r.w, r.idle); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// ExtendingWriter refreshes connection read and write deadlines before each write.
func ExtendingWriter(w http.ResponseWriter, idle time.Duration) http.ResponseWriter {
	return extendingWriter{ResponseWriter: w, idle: idle}
}

type extendingWriter struct {
	http.ResponseWriter
	idle time.Duration
}

func (w extendingWriter) Write(p []byte) (int, error) {
	if err := extendDeadlines(w.ResponseWriter, w.idle); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(p)
}

func (w extendingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func extendDeadlines(w http.ResponseWriter, idle time.Duration) error {
	deadline := time.Now().Add(idle)
	c := http.NewResponseController(w)
	if err := c.SetReadDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if err := c.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}
