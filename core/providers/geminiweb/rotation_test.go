package geminiweb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/cookies"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

func TestComputeNextRotateDelay(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	fixedHalfJitter := func(maxD time.Duration) time.Duration { return maxD / 2 }

	t.Run("active account uses default 9m plus jitter", func(t *testing.T) {
		got := computeNextRotateDelay(0, 9*time.Minute, now.Add(-2*time.Minute), now, fixedHalfJitter)
		// base=9m, jitter=(9m/3)/2 = 1m30s -> 10m30s
		want := 10*time.Minute + 30*time.Second
		if got != want {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("idle account doubles interval up to 60m cap", func(t *testing.T) {
		got := computeNextRotateDelay(0, 9*time.Minute, now.Add(-30*time.Minute), now, func(time.Duration) time.Duration { return 0 })
		if got != 18*time.Minute {
			t.Fatalf("got %v, want 18m", got)
		}
		capped := computeNextRotateDelay(45*time.Minute, 9*time.Minute, now.Add(-3*time.Hour), now, func(time.Duration) time.Duration { return 0 })
		if capped != 60*time.Minute {
			t.Fatalf("got %v, want 60m cap", capped)
		}
	})

	t.Run("respects server interval clamped to 60s..3600s", func(t *testing.T) {
		low := computeNextRotateDelay(10*time.Second, 9*time.Minute, now, now, func(time.Duration) time.Duration { return 0 })
		if low != 60*time.Second {
			t.Fatalf("low clamp: got %v, want 60s", low)
		}
		high := computeNextRotateDelay(2*time.Hour, 9*time.Minute, now, now, func(time.Duration) time.Duration { return 0 })
		if high != 60*time.Minute {
			t.Fatalf("high clamp: got %v, want 60m", high)
		}
	})
}

func TestDecollideRotationTimers(t *testing.T) {
	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	a1 := &managedAccount{nextRotateAt: base}
	a2 := &managedAccount{nextRotateAt: base.Add(500 * time.Millisecond)}
	a3 := &managedAccount{nextRotateAt: base.Add(1 * time.Second)}

	decollideRotationTimers([]*managedAccount{a1, a2, a3}, rotationMinSpacing)

	if diff := a2.nextRotateAt.Sub(a1.nextRotateAt); diff < rotationMinSpacing {
		t.Fatalf("a1/a2 too close: %v", diff)
	}
	if diff := a3.nextRotateAt.Sub(a2.nextRotateAt); diff < rotationMinSpacing {
		t.Fatalf("a2/a3 too close: %v", diff)
	}
}

func TestAccountManagerPersistsRotatedCookiesAcrossRestarts(t *testing.T) {
	stateDir := t.TempDir()
	initialCookie := "__Secure-1PSID=orig-psid; __Secure-1PSIDTS=orig-ts; SID=orig-sid"
	key := schemas.Key{
		ID:    "acct-1",
		Value: *schemas.NewSecretVar(initialCookie),
	}

	mgr1 := newAccountManagerWithOptions(nil, nil, stateDir, 0)
	defer mgr1.Close()

	c1, err := mgr1.getClient(key)
	if err != nil {
		t.Fatalf("getClient failed: %v", err)
	}
	if c1.FilePath == "" {
		t.Fatal("expected non-empty FilePath for cookie persistence")
	}

	// Simulate rotated cookie saved to the account's state file.
	rotatedCookie := "__Secure-1PSID=orig-psid; __Secure-1PSIDTS=rotated-ts-2; SID=orig-sid"
	if err := os.MkdirAll(filepath.Dir(c1.FilePath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := cookies.SaveCredentialFile(c1.FilePath, cookies.CredentialFile{
		Name:      "acct-1",
		Cookies:   rotatedCookie,
		RotatedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("SaveCredentialFile: %v", err)
	}

	// Simulate Bifrost restart with a fresh accountManager and the same Key.Value.
	mgr2 := newAccountManagerWithOptions(nil, nil, stateDir, 0)
	defer mgr2.Close()

	c2, err := mgr2.getClient(key)
	if err != nil {
		t.Fatalf("getClient after restart failed: %v", err)
	}
	if !strings.Contains(c2.CookieHeader(), "__Secure-1PSIDTS=rotated-ts-2") {
		t.Fatalf("expected rotated cookie loaded after restart, got: %s", c2.CookieHeader())
	}

	// Pasting a new cookie in Key.Value must not load the old state file.
	freshKey := schemas.Key{
		ID:    "acct-1",
		Value: *schemas.NewSecretVar("__Secure-1PSID=new-psid; __Secure-1PSIDTS=new-ts; SID=new-sid"),
	}
	c3, err := mgr2.getClient(freshKey)
	if err != nil {
		t.Fatalf("getClient with fresh key failed: %v", err)
	}
	if !strings.Contains(c3.CookieHeader(), "__Secure-1PSIDTS=new-ts") {
		t.Fatalf("expected newly pasted cookie to bypass old state, got: %s", c3.CookieHeader())
	}
}
