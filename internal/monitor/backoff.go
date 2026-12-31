package monitor

import (
	"errors"
	"math"
	"time"
)

const (
	maxRateLimitBackoff = 15 * time.Minute
	maxEmptyFeedBackoff = 5 * time.Minute
	pollJitterFraction  = 0.12
	pauseJitterFraction = 0.33
)

// nextBackoffWait chooses the unjittered sleep before the next poll.
// Empty-feed soft risk control uses a smooth adaptive cooldown (e.g. 90s ->
// 150s -> 250s -> cap 300s) and immediately resets to interval on recovery.
// Hard rate-limit and other retryable errors use exponential backoff up to
// maxRateLimitBackoff.
func nextBackoffWait(interval time.Duration, err error, prior time.Duration) time.Duration {
	if interval <= 0 {
		interval = time.Minute
	}
	var be *biliError
	if !errors.As(err, &be) || !be.Retry {
		return interval
	}
	if be.Kind == "empty_feed" {
		return nextEmptyFeedWait(interval, prior)
	}
	wait := prior
	if wait < interval {
		wait = interval
	}
	wait *= 2
	if wait > maxRateLimitBackoff {
		wait = maxRateLimitBackoff
	}
	return wait
}

func nextEmptyFeedWait(interval, prior time.Duration) time.Duration {
	capWait := maxEmptyFeedBackoff
	if interval > capWait {
		capWait = interval
	}
	if prior <= interval {
		first := interval + interval/2
		if first > capWait {
			return capWait
		}
		return first
	}
	next := prior + (prior*2)/3
	if next > capWait {
		return capWait
	}
	return next
}

// jitterDuration applies symmetric ±fraction jitter to base using unit in [0, 1).
func jitterDuration(base time.Duration, fraction, unit float64) time.Duration {
	if base <= 0 || fraction <= 0 {
		return base
	}
	if unit < 0 {
		unit = 0
	}
	if unit >= 1 {
		unit = math.Nextafter(1, 0)
	}
	scale := 1 + (unit*2-1)*fraction
	out := time.Duration(math.Round(float64(base) * scale))
	if out <= 0 {
		return base
	}
	return out
}
