package app

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/config"
)

func testConfig(t *testing.T) config.Config {
	c := config.Defaults()
	c.DataDir = t.TempDir()
	c.DataAddress, c.AdminAddress = "127.0.0.1:0", "127.0.0.1:0"
	return c
}

func get(t *testing.T, addr net.Addr, path string) int {
	t.Helper()
	res, err := http.Get("http://" + addr.String() + path)
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}

func TestRunServesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addresses := make(chan [2]net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, testConfig(t), "test", func(d, a net.Addr) { addresses <- [2]net.Addr{d, a} })
	}()

	select {
	case a := <-addresses:
		for _, check := range []struct {
			addr net.Addr
			path string
			code int
		}{{a[0], "/healthz", 204}, {a[0], "/readyz", 404}, {a[1], "/healthz", 204}, {a[1], "/readyz", 204}} {
			if code := get(t, check.addr, check.path); code != check.code {
				t.Errorf("%s%s: %d", check.addr, check.path, code)
			}
		}
	case err := <-done:
		t.Fatal(err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not complete")
	}
}

func TestRunFailsWhenAListenerCannotOpen(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	c := testConfig(t)
	c.AdminAddress = busy.Addr().String()
	if err := Run(context.Background(), c, "test"); err == nil {
		t.Fatal("expected error")
	}
}
