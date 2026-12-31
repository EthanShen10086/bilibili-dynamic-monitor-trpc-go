package monitor

import (
	"math"
	"sync"
	"time"
)

const (
	adaptiveWindowSize         = 20
	adaptiveMinSamples         = 5
	adaptiveAdvisoryMinSamples = 10
	adaptiveStepUpRatio        = 0.40
	adaptiveStepDownRatio      = 0.15
	adaptiveAdvisoryRatio      = 0.50
	policyAdvisoryNeedSessData = "need_sessdata"
)

var adaptiveIntervalCandidates = []time.Duration{
	75 * time.Second,
	90 * time.Second,
	110 * time.Second,
}

type policyChange struct {
	Reason         string
	EmptyFeedRatio float64
	FromSeconds    int
	ToSeconds      int
	HasCookie      bool
	Advisory       bool
}

// adaptivePolicy tracks a rolling window of feed_space outcomes and smoothly
// adjusts the base poll interval within [baseInterval, 110s] to ease pressure
// on Bilibili while staying well within the 3-minute timeliness ceiling.
type adaptivePolicy struct {
	mu        sync.Mutex
	steps     []time.Duration
	stepIdx   int
	hasCookie bool
	window    []bool
	pos       int
	count     int
	advisory  bool
}

func newAdaptivePolicy(baseInterval time.Duration, hasCookie bool) *adaptivePolicy {
	if baseInterval <= 0 {
		baseInterval = time.Minute
	}
	steps := []time.Duration{baseInterval}
	for _, cand := range adaptiveIntervalCandidates {
		if cand > baseInterval {
			steps = append(steps, cand)
		}
	}
	return &adaptivePolicy{
		steps:     steps,
		hasCookie: hasCookie,
		window:    make([]bool, adaptiveWindowSize),
	}
}

func (p *adaptivePolicy) Interval() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.steps[p.stepIdx]
}

func (p *adaptivePolicy) Advisory() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.advisory
}

// Record adds a feed_space outcome (emptyFeed=true for empty_feed soft risk,
// false for list_ok) and returns any base-interval shift that occurred.
func (p *adaptivePolicy) Record(emptyFeed bool) (policyChange, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.window[p.pos] = emptyFeed
	p.pos = (p.pos + 1) % len(p.window)
	if p.count < len(p.window) {
		p.count++
	}
	ratio := p.emptyRatioLocked()
	rounded := math.Round(ratio*1000) / 1000
	p.advisory = !p.hasCookie && p.count >= adaptiveAdvisoryMinSamples && ratio >= adaptiveAdvisoryRatio

	nextIdx, reason := p.nextStepLocked(emptyFeed, ratio)
	if nextIdx == p.stepIdx {
		return policyChange{
			EmptyFeedRatio: rounded,
			HasCookie:      p.hasCookie,
			Advisory:       p.advisory,
		}, false
	}
	from := p.steps[p.stepIdx]
	to := p.steps[nextIdx]
	p.stepIdx = nextIdx
	return policyChange{
		Reason:         reason,
		EmptyFeedRatio: rounded,
		FromSeconds:    int(from / time.Second),
		ToSeconds:      int(to / time.Second),
		HasCookie:      p.hasCookie,
		Advisory:       p.advisory,
	}, true
}

func (p *adaptivePolicy) emptyRatioLocked() float64 {
	if p.count == 0 {
		return 0
	}
	empties := 0
	for i := 0; i < p.count; i++ {
		if p.window[i] {
			empties++
		}
	}
	return float64(empties) / float64(p.count)
}

func (p *adaptivePolicy) nextStepLocked(emptyFeed bool, ratio float64) (int, string) {
	if p.count < adaptiveMinSamples {
		return p.stepIdx, ""
	}
	if emptyFeed && ratio > adaptiveStepUpRatio && p.stepIdx < len(p.steps)-1 {
		return p.stepIdx + 1, "empty_feed_high"
	}
	if !emptyFeed && ratio < adaptiveStepDownRatio && p.stepIdx > 0 {
		return p.stepIdx - 1, "empty_feed_recovered"
	}
	return p.stepIdx, ""
}
