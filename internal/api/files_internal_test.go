package api

import (
	"errors"
	"syscall"
	"testing"

	"github.com/sandrolain/entitybase/internal/httpx"
)

func TestMapBlobENOSPC(t *testing.T) {
	err := mapBlobError(errors.Join(errors.New("sync failed"), syscall.ENOSPC), nil)
	var failure *httpx.Failure
	if !errors.As(err, &failure) || failure.Code != 507 {
		t.Fatalf("mapped error=%v, want HTTP 507", err)
	}
}
