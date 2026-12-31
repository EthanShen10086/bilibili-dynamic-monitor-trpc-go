package monitor

import (
	"testing"
	"time"
)

func TestEmptyFeedAdaptiveBackoffAndReset(t *testing.T) {
	interval := time.Minute
	err := &biliError{Retry: true, Kind: "empty_feed", Text: "动态列表是空的"}

	// First empty_feed: 60s -> 90s
	w1 := nextBackoffWait(interval, err, 0)
	if w1 != 90*time.Second {
		t.Fatalf("first empty_feed wait = %v, want 90s", w1)
	}
	// Second consecutive: 90s -> 150s
	w2 := nextBackoffWait(interval, err, w1)
	if w2 != 150*time.Second {
		t.Fatalf("second empty_feed wait = %v, want 150s", w2)
	}
	// Third consecutive: 150s -> 250s
	w3 := nextBackoffWait(interval, err, w2)
	if w3 != 250*time.Second {
		t.Fatalf("third empty_feed wait = %v, want 250s", w3)
	}
	// Fourth consecutive: capped at 300s (5m)
	w4 := nextBackoffWait(interval, err, w3)
	if w4 != maxEmptyFeedBackoff {
		t.Fatalf("fourth empty_feed wait = %v, want %v", w4, maxEmptyFeedBackoff)
	}
	// Recovery resets immediately to normal interval
	if got := nextBackoffWait(interval, nil, w4); got != interval {
		t.Fatalf("recovery wait = %v, want %v", got, interval)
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

func TestJitterDurationBounds(t *testing.T) {
	base := time.Minute
	low := jitterDuration(base, pollJitterFraction, 0)
	mid := jitterDuration(base, pollJitterFraction, 0.5)
	high := jitterDuration(base, pollJitterFraction, 0.999999)

	minWant := time.Duration(float64(base) * (1 - pollJitterFraction))
	maxWant := time.Duration(float64(base) * (1 + pollJitterFraction))
	if low < minWant || low > base {
		t.Fatalf("low jitter = %v, want [%v, %v]", low, minWant, base)
	}
	if mid != base {
		t.Fatalf("mid jitter = %v, want %v", mid, base)
	}
	if high <= base || high > maxWant {
		t.Fatalf("high jitter = %v, want (%v, %v]", high, base, maxWant)
	}

	// Inter-request pacing: 450ms ± 33% -> [300ms, 600ms]
	pLow := jitterDuration(450*time.Millisecond, pauseJitterFraction, 0)
	pHigh := jitterDuration(450*time.Millisecond, pauseJitterFraction, 0.999999)
	if pLow < 300*time.Millisecond || pHigh > 600*time.Millisecond {
		t.Fatalf("pause jitter = [%v, %v], want within [300ms, 600ms]", pLow, pHigh)
	}
}
