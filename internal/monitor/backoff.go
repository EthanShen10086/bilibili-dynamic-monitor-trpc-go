package monitor

import (
	"errors"
	"time"
)

const maxRateLimitBackoff = 15 * time.Minute

// nextBackoffWait chooses the sleep before the next poll. Empty-feed failures stay
// on the normal interval (no exponential growth). Rate-limit and other retryable
// errors keep exponential backoff up to maxRateLimitBackoff.
func nextBackoffWait(interval time.Duration, err error, prior time.Duration) time.Duration {
	if interval <= 0 {
		interval = time.Minute
	}
	var be *biliError
	if !errors.As(err, &be) || !be.Retry {
		return interval
	}
	if be.Kind == "empty_feed" {
		return interval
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
