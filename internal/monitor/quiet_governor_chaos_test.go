package monitor

import (
	"context"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func shanghai() *time.Location { return time.FixedZone("CST", 8*3600) }

func TestQuietHours_DefaultsAndWindow(t *testing.T) {
	q, err := resolveQuietHours(nil, "", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	sh := shanghai()
	cases := []struct {
		h, m int
		want bool
	}{{1, 29, false}, {1, 30, true}, {3, 0, true}, {4, 59, true}, {5, 0, false}, {6, 0, false}, {7, 0, false}, {15, 0, false}}
	for _, c := range cases {
		got := q.Active(time.Date(2027, 1, 2, c.h, c.m, 0, 0, sh))
		if got != c.want {
			t.Fatalf("%02d:%02d active=%v want %v", c.h, c.m, got, c.want)
		}
	}
	// Same instant expressed in UTC: 19:00 UTC == 03:00 UTC+8.
	if !q.Active(time.Date(2027, 1, 1, 19, 0, 0, 0, time.UTC)) {
		t.Fatal("quiet hours must be evaluated in Asia/Shanghai")
	}
	off := false
	q2, _ := resolveQuietHours(&off, "", "", "", 0)
	if q2.Active(time.Date(2027, 1, 2, 3, 0, 0, 0, sh)) {
		t.Fatal("disabled quiet hours must never be active")
	}
	// Window crossing midnight.
	q3, err := resolveQuietHours(nil, "", "23:00", "02:00", 210)
	if err != nil || !q3.Active(time.Date(2027, 1, 2, 1, 0, 0, 0, sh)) || q3.Active(time.Date(2027, 1, 2, 12, 0, 0, 0, sh)) {
		t.Fatalf("cross-midnight window failed: %+v %v", q3, err)
	}
	for _, bad := range [][3]string{{"", "25:00", ""}, {"", "", "1:99"}, {"Mars/Base", "", ""}} {
		if _, err := resolveQuietHours(nil, bad[0], bad[1], bad[2], 0); err == nil {
			t.Fatalf("expected error for %v", bad)
		}
	}
	if _, err := resolveQuietHours(nil, "", "", "", 240); err == nil {
		t.Fatal("interval above 210s must be rejected")
	}
	if _, err := resolveQuietHours(nil, "", "", "", 30); err == nil {
		t.Fatal("interval below 60s must be rejected")
	}
	if _, err := parseClockMinutes("0100"); err == nil {
		t.Fatal("expected format error")
	}
}

func TestQuietHours_SlowsPollingWithinCeiling(t *testing.T) {
	now := time.Date(2027, 1, 2, 3, 0, 0, 0, shanghai())
	anon := &stubListSource{fn: func(int) ([]post, error) { return []post{{ID: "1"}}, nil }}
	a, _ := newTestAppForFallback(t, anon, nil, nil, &now)
	a.Config.QuietHours, _ = resolveQuietHours(nil, "", "", "", 0)
	if got := a.nextWait(nil, 0); got != 195*time.Second {
		t.Fatalf("quiet-hours interval = %v, want 195s", got)
	}
	if got := a.capGovernedSuccessWait(nil, 215*time.Second); got != 210*time.Second {
		t.Fatalf("jittered quiet wait must be capped at 210s, got %v", got)
	}
	if got := a.capGovernedSuccessWait(riskErr352(), 5*time.Minute); got != 5*time.Minute {
		t.Fatalf("errors are not capped here, got %v", got)
	}
	now = time.Date(2027, 1, 2, 5, 0, 0, 0, shanghai())
	if got := a.nextWait(nil, 0); got != 60*time.Second {
		t.Fatalf("05:00 should restore normal interval, got %v", got)
	}
	now = time.Date(2027, 1, 2, 12, 0, 0, 0, shanghai())
	if got := a.nextWait(nil, 0); got != 60*time.Second {
		t.Fatalf("daytime interval = %v, want 60s", got)
	}
	if got := a.capGovernedSuccessWait(nil, 65*time.Second); got != 65*time.Second {
		t.Fatalf("daytime jitter untouched, got %v", got)
	}
}

func TestRiskGovernor_AIMDBoostAndDecay(t *testing.T) {
	g := newRiskGovernor()
	now := time.Date(2027, 1, 2, 3, 0, 0, 0, shanghai())
	refreshes := 0
	pattern := []bool{false, true, true, false, true, false, true, true, false, true} // 60% risky
	for _, risky := range pattern {
		r, _, _, _ := g.observe(risky, now)
		if r {
			refreshes++
		}
		now = now.Add(time.Minute)
	}
	if g.floor() != governorStormInterval {
		t.Fatalf("expected storm floor 210s, got %v", g.floor())
	}
	if refreshes != 1 {
		t.Fatalf("expected exactly one proactive refresh within spacing, got %d", refreshes)
	}
	// Moderate spike 40%.
	g2 := newRiskGovernor()
	for i := 0; i < 10; i++ {
		g2.observe(i%5 >= 3, now) // 40% risky, ends on a risky poll
	}
	if g2.floor() != governorBoostInterval {
		t.Fatalf("expected boost floor 180s, got %v", g2.floor())
	}
	// Decay one level per 3 consecutive clean polls.
	for i := 0; i < 3; i++ {
		g.observe(false, now)
	}
	if g.floor() != governorBoostInterval {
		t.Fatalf("expected decay to 180s, got %v", g.floor())
	}
	for i := 0; i < 3; i++ {
		g.observe(false, now)
	}
	if g.floor() != 0 {
		t.Fatalf("expected decay to normal, got %v", g.floor())
	}
	if (*riskGovernor)(nil).floor() != 0 {
		t.Fatal("nil governor floor")
	}
	// Refresh spacing allows another refresh later.
	g3 := newRiskGovernor()
	count := 0
	for i := 0; i < 40; i++ {
		if r, _, _, _ := g3.observe(true, now); r {
			count++
		}
		now = now.Add(time.Minute)
	}
	if count < 3 {
		t.Fatalf("expected refreshes spaced over time, got %d", count)
	}
}

func TestRiskGovernor_AppIntegrationAndProactiveRefresh(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, shanghai())
	anon := &stubListSource{fn: func(int) ([]post, error) { return nil, nil }}
	a, _ := newTestAppForFallback(t, anon, nil, nil, &now)
	for i := 0; i < 8; i++ {
		a.observeGovernor(context.Background(), true)
	}
	if a.effectivePollInterval() < governorBoostInterval {
		t.Fatalf("governor should widen interval, got %v", a.effectivePollInterval())
	}
	_, bc := newTestBiliServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
	})
	bc.proactiveRefresh(context.Background())
	bc.proactiveRefresh(context.Background()) // cooldown: no-op
	a.Source = bc
	a.observeGovernor(context.Background(), true)
}

func TestAuthFallback_DailyBudgetGuard(t *testing.T) {
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	auth := &stubListSource{fn: func(int) ([]post, error) { return []post{{ID: "1"}}, nil }}
	m := newAuthFallbackManager(auth, nil, func() time.Time { return now }, nil)
	for i := 0; i < authFallbackDailyBudget; i++ {
		if _, out, _ := m.TryList(context.Background(), 1); out != "ok" {
			t.Fatalf("call %d: %s", i, out)
		}
		now = now.Add(21 * time.Minute) // spread across the day, hourly budget never binds
	}
	if _, out, _ := m.TryList(context.Background(), 1); out != "daily_budget_skipped" {
		t.Fatalf("expected daily budget skip, got %s", out)
	}
	now = now.Add(24 * time.Hour)
	if _, out, _ := m.TryList(context.Background(), 1); out != "ok" {
		t.Fatalf("daily budget should roll over, got %s", out)
	}
}

// chaosSource simulates overnight Bilibili behaviour.
type chaosSource struct {
	rng      *rand.Rand
	items    []post
	calls    int
	authCall int
	auth     bool
}

func (c *chaosSource) List(_ context.Context, _ int64) ([]post, error) {
	if c.auth {
		c.authCall++
		return append([]post(nil), c.items...), nil
	}
	c.calls++
	x := c.rng.Float64()
	switch {
	case x < 0.50:
		return nil, &biliError{Code: -1, Text: "empty", Retry: true, Kind: "empty_feed"}
	case x < 0.58:
		return nil, riskErr352()
	}
	return append([]post(nil), c.items...), nil
}

func (c *chaosSource) Detail(_ context.Context, id string) (post, error) {
	return post{ID: id, Ready: true, Author: "tester", Summary: "detail " + id}, nil
}

func (c *chaosSource) Pin(_ context.Context, _ int, _ string) (pinInfo, bool, error) {
	return pinInfo{}, false, nil
}

func TestChaos_OvernightRiskStormSelfHealing(t *testing.T) {
	sh := shanghai()
	now := time.Date(2027, 1, 2, 3, 0, 0, 0, sh)
	end := time.Date(2027, 1, 2, 5, 0, 0, 0, sh)
	anon := &chaosSource{rng: rand.New(rand.NewSource(352)), items: []post{{ID: "5001", Ready: true, Author: "tester", Summary: "old"}}}
	auth := &chaosSource{auth: true, items: anon.items}
	a, _ := newTestAppForFallback(t, anon, auth, nil, &now)
	a.Config.QuietHours, _ = resolveQuietHours(nil, "", "", "", 0)
	a.Config.Webhook = "https://example.invalid/hook"
	var sent []card
	a.Send = fiSender{fn: func(c card) error { sent = append(sent, c); return nil }}

	// Baseline poll succeeds anonymously.
	anon.rng = rand.New(rand.NewSource(1))
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	anon.rng = rand.New(rand.NewSource(352))
	lastOK := now
	maxBlind := time.Duration(0)
	baseWait := time.Duration(0)
	posted := false
	deliveredAt := time.Time{}
	postedAt := time.Date(2027, 1, 2, 4, 0, 0, 0, sh)
	polls := 0
	for now.Before(end) {
		if !posted && !now.Before(postedAt) {
			posted = true
			np := post{ID: "5002", Ready: true, Author: "tester", Summary: "mid-storm dynamic"}
			anon.items = append([]post{np}, anon.items...)
			auth.items = anon.items
		}
		err := a.Poll(context.Background())
		polls++
		baseWait = a.nextWait(err, baseWait)
		sleep := jitterWait(baseWait, err, a.randUnit())
		sleep = a.capRiskBackoffForFallback(err, sleep)
		sleep = a.capFailureWaitForBlindSpot(err, sleep)
		sleep = a.capGovernedSuccessWait(err, sleep)
		a.note(err, sleep)
		if err == nil {
			lastOK = now
		}
		for _, c := range sent {
			if deliveredAt.IsZero() && strings.Contains(c.Link+c.Body+c.Title, "5002") {
				deliveredAt = now
			}
		}
		now = now.Add(sleep)
		if b := now.Sub(lastOK); b > maxBlind {
			maxBlind = b
		}
		if b := a.state.BlindSpotSeconds; time.Duration(b*float64(time.Second)) > maxBlind {
			maxBlind = time.Duration(b * float64(time.Second))
		}
	}
	t.Logf("polls=%d anonCalls=%d authCalls=%d maxBlind=%v delivered=%v", polls, anon.calls, auth.authCall, maxBlind, deliveredAt)
	if b, err := os.ReadFile(filepath.Join(a.Config.Root, "var", "events.log")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if line != "" {
				t.Log(line)
			}
		}
	}
	if maxBlind >= 5*time.Minute {
		t.Fatalf("max blind spot %v >= 5m", maxBlind)
	}
	if auth.authCall > 2*authFallbackHourlyBudget {
		t.Fatalf("SESSDATA calls %d exceed safe budget", auth.authCall)
	}
	if !posted || deliveredAt.IsZero() {
		t.Fatalf("mid-storm dynamic was not delivered (posted=%v)", posted)
	}
	if d := deliveredAt.Sub(postedAt); d >= 5*time.Minute {
		t.Fatalf("mid-storm dynamic delivered after %v", d)
	}
}
