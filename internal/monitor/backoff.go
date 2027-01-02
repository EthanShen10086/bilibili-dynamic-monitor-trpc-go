package monitor

import (
	"errors"
	"math"
	"time"
)

const (
	maxRateLimitBackoff     = 15 * time.Minute
	maxEmptyFeedBackoff     = 3 * time.Minute
	pollJitterFraction      = 0.12
	emptyFeedJitterFraction = 0.10
	pauseJitterFraction     = 0.33
)

var emptyFeedBackoffSteps = []time.Duration{
	75 * time.Second,
	110 * time.Second,
	150 * time.Second,
	maxEmptyFeedBackoff,
}

func isEmptyFeedError(err error) bool {
	var be *biliError
	return errors.As(err, &be) && be.Kind == "empty_feed"
}

// nextBackoffWait chooses the unjittered sleep before the next poll.
// Empty-feed soft risk control uses a bounded cooldown (75s -> 110s -> 150s ->
// cap 180s) so worst-case delay never exceeds 3 minutes, and resets immediately
// to interval on recovery. Hard rate-limit and other retryable errors use
// exponential backoff up to maxRateLimitBackoff.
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
	ref := prior
	if ref < interval {
		ref = interval
	}
	for _, step := range emptyFeedBackoffSteps {
		if step > ref {
			if step > capWait {
				return capWait
			}
			return step
		}
	}
	return capWait
}

// jitterWait applies symmetric jitter to base, enforcing the <=180s hard cap on empty_feed.
func jitterWait(base time.Duration, err error, unit float64) time.Duration {
	if !isEmptyFeedError(err) {
		return jitterDuration(base, pollJitterFraction, unit)
	}
	out := jitterDuration(base, emptyFeedJitterFraction, unit)
	capWait := maxEmptyFeedBackoff
	if base > capWait {
		capWait = base
	}
	if out > capWait {
		return capWait
	}
	return out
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

const (
	// blindSpotCeiling is the timeliness red line (Blind Spot > 5m alert).
	blindSpotCeiling = 300 * time.Second
	// blindSpotSafetyMargin leaves room for the next poll itself to finish
	// before the ceiling.
	blindSpotSafetyMargin = 30 * time.Second
	// minRiskRescueWait keeps a polite pause towards Bilibili even when the
	// blind-spot deadline is already close.
	minRiskRescueWait = 30 * time.Second
)

// capRiskBackoffWait shortens a hard-risk backoff sleep so the next poll starts
// before lastListOK + blindSpotCeiling - blindSpotSafetyMargin, but never below
// minRiskRescueWait. It never lengthens the wait.
func capRiskBackoffWait(wait time.Duration, lastListOK, now time.Time) time.Duration {
	if lastListOK.IsZero() {
		return wait
	}
	remaining := lastListOK.Add(blindSpotCeiling - blindSpotSafetyMargin).Sub(now)
	if remaining < minRiskRescueWait {
		remaining = minRiskRescueWait
	}
	if wait > remaining {
		return remaining
	}
	return wait
}
