package store_test

import (
	"path/filepath"
	"testing"
	"time"

	"bellhop/internal/store/storetest"
)

func TestChallengeLifecycle(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := t.Context()
	now := time.Now()

	if err := st.SaveChallenge(ctx, "login:1", `{"id":"1"}`, now.Add(time.Minute)); err != nil {
		t.Fatalf("SaveChallenge() error = %v", err)
	}
	value, found, err := st.TakeChallenge(ctx, "login:1")
	if err != nil || !found || value != `{"id":"1"}` {
		t.Fatalf("TakeChallenge() = %q, %v, %v; want value, true, nil", value, found, err)
	}
	if _, found, err := st.TakeChallenge(ctx, "login:1"); err != nil || found {
		t.Fatalf("second TakeChallenge() = found %v, error %v; want false, nil", found, err)
	}

	if err := st.SaveChallenge(ctx, "login:expired", `{"id":"2"}`, now.Add(-time.Minute)); err != nil {
		t.Fatalf("SaveChallenge(expired) error = %v", err)
	}
	if _, found, err := st.TakeChallenge(ctx, "login:expired"); err != nil || found {
		t.Fatalf("TakeChallenge(expired) = found %v, error %v; want false, nil", found, err)
	}

	if err := st.SaveChallenge(ctx, "login:3", `{"id":"3"}`, now.Add(time.Minute)); err != nil {
		t.Fatalf("SaveChallenge(3) error = %v", err)
	}
	removed, err := st.PruneExpiredChallenges(ctx, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("PruneExpiredChallenges() error = %v", err)
	}
	if removed != 1 {
		t.Errorf("PruneExpiredChallenges() = %d, want 1", removed)
	}
}
