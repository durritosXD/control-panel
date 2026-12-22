package auth

import (
	"testing"
	"time"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("super-secret-password-123")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	ok, err := VerifyPassword("super-secret-password-123", hash)
	if err != nil || !ok {
		t.Fatalf("expected password to verify: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword("wrong-password", hash)
	if err != nil {
		t.Fatalf("unexpected verify error: %v", err)
	}
	if ok {
		t.Fatal("expected wrong password to fail verification")
	}
}

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter(3, time.Minute, time.Minute)
	ip := "203.0.113.10"

	for i := 0; i < 3; i++ {
		if ok, _ := rl.Allow(ip); !ok {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
		rl.RecordFailure(ip)
	}

	if ok, wait := rl.Allow(ip); ok || wait <= 0 {
		t.Fatalf("expected IP to be locked out: ok=%v wait=%v", ok, wait)
	}

	rl.Reset(ip)
	if ok, _ := rl.Allow(ip); !ok {
		t.Fatal("expected IP to be allowed after Reset")
	}
}
