package monitor

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

const (
	authFallbackMinEmptyStreak = 2
	authFallbackStaleWindow    = 150 * time.Second
	authFallbackMinCooldown    = 180 * time.Second
	authFallbackHourlyBudget   = 12
	authFallbackDailyBudget    = 48
	authFallbackDailyWindow    = 24 * time.Hour
	authFallbackBudgetWindow   = time.Hour
	authCircuitOpenRisk        = time.Hour
	authCircuitOpenExpired     = 6 * time.Hour
	sessdataHealthInterval     = 12 * time.Hour

	// SessDataStatus values exposed via dynamic_monitor_sessdata_status.
	SessDataStatusUnconfigured       = 0
	SessDataStatusValid              = 1
	SessDataStatusRefreshRecommended = 2
	SessDataStatusExpired            = -1
	SessDataStatusCircuitOpen        = -2
)

type cookieInfoResult struct {
	Code      int
	Refresh   bool
	Timestamp int64
}

type cookieInfoChecker func(ctx context.Context) (cookieInfoResult, error)

type authFallbackManager struct {
	auth        source
	checkCookie cookieInfoChecker
	refresher   cookieRefresherIface
	nowFn       func() time.Time
	onEvent     func(event string, details map[string]any)

	minEmptyStreak         int
	staleWindow            time.Duration
	minCooldown            time.Duration
	hourlyBudget           int
	budgetWindow           time.Duration
	dailyBudget            int
	dailyWindow            time.Duration
	riskCircuitDuration    time.Duration
	expiredCircuitDuration time.Duration
	healthInterval         time.Duration

	mu               sync.Mutex
	metrics          Metrics
	lastCall         time.Time
	callTimes        []time.Time
	dailyCallTimes   []time.Time
	circuitOpenUntil time.Time
	circuitReason    string
	lastHealthCheck  time.Time
	status           int
}

func newAuthFallbackManager(
	auth source,
	checkCookie cookieInfoChecker,
	nowFn func() time.Time,
	onEvent func(event string, details map[string]any),
) *authFallbackManager {
	status := SessDataStatusUnconfigured
	if auth != nil {
		status = SessDataStatusValid
	}
	return &authFallbackManager{
		auth:                   auth,
		checkCookie:            checkCookie,
		nowFn:                  nowFn,
		onEvent:                onEvent,
		minEmptyStreak:         authFallbackMinEmptyStreak,
		staleWindow:            authFallbackStaleWindow,
		minCooldown:            authFallbackMinCooldown,
		hourlyBudget:           authFallbackHourlyBudget,
		budgetWindow:           authFallbackBudgetWindow,
		dailyBudget:            authFallbackDailyBudget,
		dailyWindow:            authFallbackDailyWindow,
		riskCircuitDuration:    authCircuitOpenRisk,
		expiredCircuitDuration: authCircuitOpenExpired,
		healthInterval:         sessdataHealthInterval,
		status:                 status,
	}
}

func (m *authFallbackManager) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *authFallbackManager) Enabled() bool {
	return m != nil && m.auth != nil
}

func (m *authFallbackManager) SetMetrics(met Metrics) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.metrics = met
	status := m.status
	m.mu.Unlock()
	if bc, ok := m.auth.(*biliClient); ok {
		bc.Metrics = met
	}
	if met != nil {
		met.SetSessDataStatus(status)
	}
}

func (m *authFallbackManager) Status() int {
	if m == nil {
		return SessDataStatusUnconfigured
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *authFallbackManager) setStatusLocked(status int) {
	m.status = status
	if m.metrics != nil {
		m.metrics.SetSessDataStatus(status)
	}
}

func (m *authFallbackManager) SetRefresher(r cookieRefresherIface) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.refresher = r
	m.mu.Unlock()
}

func (m *authFallbackManager) incResult(result string) {
	m.mu.Lock()
	met := m.metrics
	m.mu.Unlock()
	if met != nil {
		met.IncAuthFallback(result)
	}
}

func (m *authFallbackManager) incRefresh(result string) {
	m.mu.Lock()
	met := m.metrics
	m.mu.Unlock()
	if met != nil {
		met.IncSessDataRefresh(result)
	}
}

func (m *authFallbackManager) emit(event string, details map[string]any) {
	if m != nil && m.onEvent != nil {
		m.onEvent(event, details)
	}
}

// ShouldTrigger reports whether anonymous empty_feed conditions warrant a single
// on-demand authenticated fallback call to protect timeliness.
func (m *authFallbackManager) ShouldTrigger(emptyStreak int, lastListOK time.Time) bool {
	if !m.Enabled() {
		return false
	}
	if emptyStreak >= m.minEmptyStreak {
		return true
	}
	if !lastListOK.IsZero() && m.now().Sub(lastListOK) >= m.staleWindow {
		return true
	}
	return false
}

// RescueAvailable reports whether the SESSDATA fallback is configured, healthy
// and not circuit-open. Cooldown and hourly budget are deliberately not checked
// here: they are temporary and enforced by TryList itself.
func (m *authFallbackManager) RescueAvailable() bool {
	if !m.Enabled() {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.circuitOpenUntil.IsZero() && m.now().Before(m.circuitOpenUntil) {
		return false
	}
	// Status 0 (unconfigured) is not rejected here: MaybeCheckHealth reports 0
	// when no cookie checker is wired even though an auth source exists, and
	// Enabled() already covers the truly unconfigured case.
	switch m.status {
	case SessDataStatusExpired, SessDataStatusCircuitOpen:
		return false
	}
	return true
}

func (m *authFallbackManager) pruneCallsLocked(now time.Time) {
	cutoff := now.Add(-m.budgetWindow)
	keep := m.callTimes[:0]
	for _, ts := range m.callTimes {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	m.callTimes = keep
}

func (m *authFallbackManager) reserveSlot(now time.Time) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.circuitOpenUntil.IsZero() && now.Before(m.circuitOpenUntil) {
		return "circuit_open", false
	}
	if !m.circuitOpenUntil.IsZero() && !now.Before(m.circuitOpenUntil) {
		m.circuitOpenUntil = time.Time{}
		m.circuitReason = ""
		if m.status == SessDataStatusCircuitOpen {
			m.setStatusLocked(SessDataStatusValid)
		}
	}
	if !m.lastCall.IsZero() && now.Sub(m.lastCall) < m.minCooldown {
		return "cooldown_skipped", false
	}
	m.pruneCallsLocked(now)
	if len(m.callTimes) >= m.hourlyBudget {
		return "budget_skipped", false
	}
	if m.dailyBudget > 0 {
		cutoff := now.Add(-m.dailyWindow)
		daily := 0
		for _, ts := range m.dailyCallTimes {
			if ts.After(cutoff) {
				daily++
			}
		}
		if daily >= m.dailyBudget {
			return "daily_budget_skipped", false
		}
	}
	m.lastCall = now
	m.callTimes = append(m.callTimes, now)
	m.dailyCallTimes = append(m.dailyCallTimes, now)
	m.pruneDailyLocked(now)
	return "", true
}

// TryList executes at most one authenticated List call if all account-safety
// guardrails (circuit breaker, cooldown, hourly budget) pass.
func (m *authFallbackManager) TryList(ctx context.Context, mid int64) ([]post, string, error) {
	if !m.Enabled() {
		return nil, "unconfigured", nil
	}
	now := m.now()
	if skipReason, ok := m.reserveSlot(now); !ok {
		m.incResult(skipReason)
		m.emit("auth_fallback_skipped", map[string]any{"reason": skipReason})
		return nil, skipReason, nil
	}

	items, err := m.auth.List(ctx, mid)
	if err == nil {
		m.incResult("ok")
		m.emit("auth_fallback_ok", map[string]any{"count": len(items)})
		return items, "ok", nil
	}

	outcome := m.handleAuthError(err)
	m.incResult(outcome)
	return nil, outcome, err
}

func (m *authFallbackManager) handleAuthError(err error) string {
	if isEmptyFeedError(err) {
		m.emit("auth_fallback_empty_feed", map[string]any{"reason": safeLogReason(err)})
		return "empty_feed"
	}
	if isAuthExpiredError(err) {
		m.tripCircuit(m.expiredCircuitDuration, "expired", SessDataStatusExpired)
		return "expired"
	}
	if isAuthRiskError(err) {
		m.tripCircuit(m.riskCircuitDuration, "risk_blocked", SessDataStatusCircuitOpen)
		return "risk_blocked"
	}
	m.emit("auth_fallback_failed", map[string]any{"reason": safeLogReason(err)})
	return "risk_blocked"
}

func (m *authFallbackManager) tripCircuit(dur time.Duration, reason string, status int) {
	now := m.now()
	m.mu.Lock()
	m.circuitOpenUntil = now.Add(dur)
	m.circuitReason = reason
	m.setStatusLocked(status)
	until := m.circuitOpenUntil
	m.mu.Unlock()
	m.emit("auth_circuit_opened", map[string]any{
		"reason":       reason,
		"open_seconds": int(dur / time.Second),
		"until":        until.UTC().Format(time.RFC3339),
	})
}

// MaybeCheckHealth runs a gentle read-only cookie/info probe on startup and at
// most once every 12 hours when SESSDATA is configured and circuit is closed.
func (m *authFallbackManager) MaybeCheckHealth(ctx context.Context) {
	if m == nil {
		return
	}
	if !m.Enabled() || m.checkCookie == nil {
		m.mu.Lock()
		m.setStatusLocked(SessDataStatusUnconfigured)
		m.mu.Unlock()
		return
	}
	now := m.now()
	m.mu.Lock()
	if !m.circuitOpenUntil.IsZero() && now.Before(m.circuitOpenUntil) {
		m.mu.Unlock()
		return
	}
	if !m.lastHealthCheck.IsZero() && now.Sub(m.lastHealthCheck) < m.healthInterval {
		m.mu.Unlock()
		return
	}
	m.lastHealthCheck = now
	m.mu.Unlock()

	info, err := m.checkCookie(ctx)
	if err != nil {
		if isAuthExpiredError(err) {
			m.tripCircuit(m.expiredCircuitDuration, "cookie_info_expired", SessDataStatusExpired)
			return
		}
		if isAuthRiskError(err) {
			m.tripCircuit(m.riskCircuitDuration, "cookie_info_risk", SessDataStatusCircuitOpen)
			return
		}
		m.emit("sessdata_health_check_failed", map[string]any{"reason": safeLogReason(err)})
		return
	}
	m.applyCookieInfo(ctx, info)
}

func (m *authFallbackManager) applyCookieInfo(ctx context.Context, info cookieInfoResult) {
	switch {
	case info.Code == -101:
		m.tripCircuit(m.expiredCircuitDuration, "cookie_info_expired", SessDataStatusExpired)
	case isBiliRiskAPICode(info.Code):
		m.tripCircuit(m.riskCircuitDuration, "cookie_info_risk", SessDataStatusCircuitOpen)
	case info.Code == 0 && info.Refresh:
		m.mu.Lock()
		m.setStatusLocked(SessDataStatusRefreshRecommended)
		refresher := m.refresher
		m.mu.Unlock()
		m.emit("sessdata_health_checked", map[string]any{
			"status":              SessDataStatusRefreshRecommended,
			"refresh_recommended": true,
		})
		if refresher != nil {
			m.tryAutoRefresh(ctx, refresher, info.Timestamp)
		}
	case info.Code == 0:
		m.mu.Lock()
		m.setStatusLocked(SessDataStatusValid)
		m.mu.Unlock()
		m.emit("sessdata_health_checked", map[string]any{
			"status":              SessDataStatusValid,
			"refresh_recommended": false,
		})
	default:
		m.emit("sessdata_health_checked", map[string]any{
			"code": info.Code,
		})
	}
}

func (m *authFallbackManager) tryAutoRefresh(ctx context.Context, refresher cookieRefresherIface, timestampMs int64) {
	outcome, err := refresher.Refresh(ctx, timestampMs)
	if outcome != "" {
		m.incRefresh(outcome)
	}
	if outcome == "ok" {
		m.mu.Lock()
		m.setStatusLocked(SessDataStatusValid)
		m.mu.Unlock()
		return
	}
	if err != nil && isAuthExpiredError(err) {
		m.tripCircuit(m.expiredCircuitDuration, "cookie_refresh_expired", SessDataStatusExpired)
	}
}

func isAuthExpiredError(err error) bool {
	var be *biliError
	return errors.As(err, &be) && be.Code == -101
}

func isAuthRiskError(err error) bool {
	var be *biliError
	if !errors.As(err, &be) {
		return false
	}
	if isBiliRiskAPICode(be.Code) {
		return true
	}
	switch be.Code {
	case -http.StatusPreconditionFailed, -http.StatusForbidden, -http.StatusTooManyRequests,
		http.StatusPreconditionFailed, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	default:
		return false
	}
}

func (m *authFallbackManager) pruneDailyLocked(now time.Time) {
	cutoff := now.Add(-m.dailyWindow)
	keep := m.dailyCallTimes[:0]
	for _, ts := range m.dailyCallTimes {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	m.dailyCallTimes = keep
}
