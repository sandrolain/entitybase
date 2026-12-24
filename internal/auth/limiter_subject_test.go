package auth

import (
	"testing"
	"time"
)

func TestAllowSubjectUsesConfiguredPerSubjectBucket(t *testing.T) {
	now := time.Now()
	limiter := newLimiter(0, 1, 10, func() time.Time { return now })
	if ok, _ := limiter.AllowSubject("alice"); !ok {
		t.Fatal("first request was rejected")
	}
	if ok, _ := limiter.AllowSubject("alice"); ok {
		t.Fatal("second request exceeded the burst but was accepted")
	}
	if ok, _ := limiter.AllowSubject("bob"); !ok {
		t.Fatal("subject buckets were shared")
	}
}
