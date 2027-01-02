package monitor

import (
	"context"
	"sync"
	"time"
)

const (
	governorWindowSize     = 10
	governorMinSamples     = 6
	governorSpikeRatio     = 0.35
	governorBoostInterval  = 180 * time.Second
	governorStormInterval  = 210 * time.Second
	governorStormRatio     = 0.60
	governorCleanToDecay   = 3
	governorRefreshSpacing = 10 * time.Minute
	maxGovernedInterval    = 210 * time.Second
)

// riskGovernor is a proactive sliding-window AIMD controller over recent
// anonymous feed_space outcomes. When the soft/hard risk ratio spikes it
// multiplicatively widens the poll interval (bounded by maxGovernedInterval)
// and asks for a proactive anonymous session refresh before Bilibili escalates
// to -352; consecutive clean list_ok polls additively decay it back.
type riskGovernor struct {
	mu          sync.Mutex
	window      []bool
	pos         int
	count       int
	cleanStreak int
	level       int // 0 normal, 1 boost (180s), 2 storm (210s)
	lastRefresh time.Time
}

func newRiskGovernor() *riskGovernor {
	return &riskGovernor{window: make([]bool, governorWindowSize)}
}

func (g *riskGovernor) ratioLocked() float64 {
	if g.count == 0 {
		return 0
	}
	bad := 0
	for i := 0; i < g.count; i++ {
		if g.window[i] {
			bad++
		}
	}
	return float64(bad) / float64(g.count)
}

// observe records an outcome (risky=true for empty_feed or hard risk) and
// reports whether a proactive anonymous session refresh should run now.
func (g *riskGovernor) observe(risky bool, now time.Time) (refresh bool, changed bool, level int, ratio float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.window[g.pos] = risky
	g.pos = (g.pos + 1) % len(g.window)
	if g.count < len(g.window) {
		g.count++
	}
	ratio = g.ratioLocked()
	prev := g.level
	if risky {
		g.cleanStreak = 0
		if g.count >= governorMinSamples && ratio >= governorSpikeRatio {
			g.level = 1
			if ratio >= governorStormRatio {
				g.level = 2
			}
			if g.lastRefresh.IsZero() || now.Sub(g.lastRefresh) >= governorRefreshSpacing {
				g.lastRefresh = now
				refresh = true
			}
		}
	} else {
		g.cleanStreak++
		if g.level > 0 && g.cleanStreak >= governorCleanToDecay {
			g.level--
			g.cleanStreak = 0
		}
	}
	return refresh, g.level != prev, g.level, ratio
}

func (g *riskGovernor) floor() time.Duration {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch g.level {
	case 1:
		return governorBoostInterval
	case 2:
		return governorStormInterval
	}
	return 0
}

func (a *app) governor() *riskGovernor {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Governor == nil {
		a.Governor = newRiskGovernor()
	}
	return a.Governor
}

// effectivePollInterval combines the adaptive policy interval, the overnight
// quiet-hours floor and the AIMD risk governor floor, capped at 210s.
func (a *app) effectivePollInterval() time.Duration {
	interval := a.policy().Interval()
	if q := a.Config.QuietHours; q.Active(a.now()) && q.Interval > interval {
		interval = q.Interval
	}
	if f := a.governor().floor(); f > interval {
		interval = f
	}
	if interval > maxGovernedInterval && interval > a.policy().Interval() {
		interval = maxGovernedInterval
	}
	return interval
}

// observeGovernor feeds the AIMD governor and proactively refreshes the
// anonymous session when the recent risk ratio spikes.
func (a *app) observeGovernor(ctx context.Context, risky bool) {
	refresh, changed, level, ratio := a.governor().observe(risky, a.now())
	if changed {
		Event(a.Config.Root, "risk_governor_adjusted", map[string]any{
			"level":      level,
			"risk_ratio": ratio,
			"interval_s": int(a.effectivePollInterval() / time.Second),
		})
	}
	if !refresh {
		return
	}
	bc, ok := a.Source.(*biliClient)
	if !ok {
		return
	}
	Event(a.Config.Root, "anonymous_session_proactive_refresh", map[string]any{"risk_ratio": ratio})
	bc.proactiveRefresh(ctx)
}
