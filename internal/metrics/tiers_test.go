package metrics_test

import (
	"testing"
	"time"

	"bellhop/internal/metrics"
)

func TestTiersTable(t *testing.T) {
	t.Parallel()

	tiers := metrics.Tiers()
	if len(tiers) != 4 {
		t.Fatalf("Tiers() = %d resolutions, want 4", len(tiers))
	}

	wantMinRetention := map[int64]time.Duration{
		metrics.Res10s: time.Hour,
		metrics.Res1m:  24 * time.Hour,
		metrics.Res10m: 30 * 24 * time.Hour,
		metrics.Res1h:  365 * 24 * time.Hour,
	}
	ranges := make(map[string]metrics.HistoryRange)
	for _, tier := range tiers {
		want, ok := wantMinRetention[tier.Res]
		if !ok {
			t.Errorf("unexpected resolution %d", tier.Res)

			continue
		}
		if tier.MinRetention != want {
			t.Errorf("res=%d MinRetention = %v, want %v", tier.Res, tier.MinRetention, want)
		}
		if len(tier.Ranges) == 0 {
			t.Errorf("res=%d serves no ranges", tier.Res)
		}
		for _, span := range tier.Ranges {
			if span.Bucket < tier.Res {
				t.Errorf("range %q bucket = %d, want at least res %d", span.Name, span.Bucket, tier.Res)
			}
			if span.Duration > tier.MinRetention {
				t.Errorf("range %q window = %v, longer than the tier retention %v",
					span.Name, span.Duration, tier.MinRetention)
			}
			ranges[span.Name] = span
		}
	}

	for _, name := range []string{"1h", "8h", "24h", "7d", "30d", "365d"} {
		if _, ok := ranges[name]; !ok {
			t.Errorf("Tiers() misses range %q", name)
		}
	}
	if span := ranges["24h"]; span.Bucket != 300 || span.Duration != 24*time.Hour {
		t.Errorf("24h range = %+v, want window 24h bucket 300", span)
	}
	if span := ranges["365d"]; span.Bucket != 86400 || span.Duration != 365*24*time.Hour {
		t.Errorf("365d range = %+v, want window 365d bucket 86400", span)
	}
}

func TestTiersReturnsCopy(t *testing.T) {
	t.Parallel()

	tiers := metrics.Tiers()
	tiers[0].Ranges[0].Name = "broken"
	tiers[0].MinRetention = 0

	fresh := metrics.Tiers()
	if fresh[0].Ranges[0].Name != "1h" || fresh[0].MinRetention != time.Hour {
		t.Errorf("Tiers() exposes mutable state: %+v", fresh[0])
	}
}
