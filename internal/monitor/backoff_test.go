package monitor

import (
	"testing"
	"time"
)

func TestNextBackoffWaitEmptyFeedBoundedToThreeMinutes(t *testing.T) {
	interval := time.Minute
	err := &biliError{Retry: true, Kind: "empty_feed", Text: "动态列表是空的"}

	// First empty_feed: 60s -> 75s
	w1 := nextBackoffWait(interval, err, interval)
	if w1 != 75*time.Second {
		t.Fatalf("first empty_feed wait = %v, want 75s", w1)
	}
	// Second empty_feed: 75s -> 110s
	w2 := nextBackoffWait(interval, err, w1)
	if w2 != 110*time.Second {
		t.Fatalf("second empty_feed wait = %v, want 110s", w2)
	}
	// Third empty_feed: 110s -> 150s
	w3 := nextBackoffWait(interval, err, w2)
	if w3 != 150*time.Second {
		t.Fatalf("third empty_feed wait = %v, want 150s", w3)
	}
	// Fourth empty_feed: 150s -> 180s cap
	w4 := nextBackoffWait(interval, err, w3)
	if w4 != 180*time.Second {
		t.Fatalf("fourth empty_feed wait = %v, want 180s", w4)
	}
	// Stays capped at 180s
	w5 := nextBackoffWait(interval, err, w4)
	if w5 != 180*time.Second {
		t.Fatalf("fifth empty_feed wait = %v, want 180s", w5)
	}
	// Immediate reset on recovery
	if ok := nextBackoffWait(interval, nil, w5); ok != interval {
		t.Fatalf("recovery wait = %v, want %v", ok, interval)
	}
}

func TestJitterWaitEmptyFeedHardClampedAt180s(t *testing.T) {
	err := &biliError{Retry: true, Kind: "empty_feed", Text: "动态列表是空的"}
	// Even with maximum positive jitter unit=0.9999, 180s must stay <= 180s.
	got := jitterWait(180*time.Second, err, 0.9999)
	if got > 180*time.Second {
		t.Fatalf("empty_feed jittered wait = %v, must be <= 180s", got)
	}
	// Negative jitter still works smoothly (~162s at -10%).
	low := jitterWait(180*time.Second, err, 0.0)
	if low != 162*time.Second {
		t.Fatalf("empty_feed min jittered wait = %v, want 162s", low)
	}
}

func TestNextBackoffWaitHardRateLimitExponential(t *testing.T) {
	interval := time.Minute
	err := &biliError{Code: 412, Retry: true, Kind: "rate_limit", Text: "风控"}

	w1 := nextBackoffWait(interval, err, interval)
	if w1 != 2*time.Minute {
		t.Fatalf("first rate_limit wait = %v, want 2m", w1)
	}
	w2 := nextBackoffWait(interval, err, w1)
	if w2 != 4*time.Minute {
		t.Fatalf("second rate_limit wait = %v, want 4m", w2)
	}
	wCap := nextBackoffWait(interval, err, 10*time.Minute)
	if wCap != maxRateLimitBackoff {
		t.Fatalf("capped rate_limit wait = %v, want %v", wCap, maxRateLimitBackoff)
	}
}

func TestJitterDurationBounds(t *testing.T) {
	base := time.Minute
	low := jitterDuration(base, pollJitterFraction, 0)
	mid := jitterDuration(base, pollJitterFraction, 0.5)
	high := jitterDuration(base, pollJitterFraction, 0.999999)
	if mid != base {
		t.Fatalf("mid jitter = %v, want %v", mid, base)
	}
	if low < 52*time.Second || low > 54*time.Second {
		t.Fatalf("low jitter = %v, expected ~52.8s", low)
	}
	if high < 66*time.Second || high > 68*time.Second {
		t.Fatalf("high jitter = %v, expected ~67.2s", high)
	}
}
