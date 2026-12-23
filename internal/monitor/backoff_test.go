package monitor

import (
	"testing"
	"time"
)

func TestEmptyFeedKeepsNormalInterval(t *testing.T) {
	interval := time.Minute
	err := &biliError{Retry: true, Kind: "empty_feed", Text: "动态列表是空的"}
	for _, prior := range []time.Duration{0, 2 * time.Minute, 15 * time.Minute} {
		if got := nextBackoffWait(interval, err, prior); got != interval {
			t.Fatalf("prior %v got %v", prior, got)
		}
	}
}

func TestRateLimitBackoffDoublesAndCaps(t *testing.T) {
	interval := time.Minute
	err := &biliError{Retry: true, Kind: "rate_limit", Code: -412}
	if got := nextBackoffWait(interval, err, 0); got != 2*time.Minute {
		t.Fatalf("first %v", got)
	}
	if got := nextBackoffWait(interval, err, 7*time.Minute); got != 14*time.Minute {
		t.Fatalf("double %v", got)
	}
	if got := nextBackoffWait(interval, err, 10*time.Minute); got != maxRateLimitBackoff {
		t.Fatalf("cap %v", got)
	}
}

func TestSuccessResetsToInterval(t *testing.T) {
	if got := nextBackoffWait(time.Minute, nil, 15*time.Minute); got != time.Minute {
		t.Fatal(got)
	}
}
