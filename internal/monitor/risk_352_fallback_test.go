package monitor

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func riskErr352() error {
	return &biliError{Code: -352, Text: "risk", Retry: true, Kind: "rate_limit"}
}

// Reproduces 2027-01-02 03:42:20 UTC+8: anonymous -352 persists after the
// session-refresh retry while SESSDATA is healthy. The fallback must rescue
// immediately instead of sleeping ~4m46s.
func TestRisk352_RescuedImmediatelyBySESSDATAFallback(t *testing.T) {
	now := time.Date(2027, 1, 1, 19, 42, 20, 0, time.UTC)
	sample := []post{{ID: "3001", Author: "tester", Summary: "rescued"}}
	anon := &stubListSource{fn: func(int) ([]post, error) { return nil, riskErr352() }}
	auth := &stubListSource{fn: func(int) ([]post, error) { return sample, nil }}
	a, met := newTestAppForFallback(t, anon, auth, nil, &now)
	var sent []card
	a.Send = fiSender{fn: func(c card) error { sent = append(sent, c); return nil }}
	a.Config.Webhook = "https://example.invalid/hook"
	// Last anonymous success at 03:38:01 UTC+8 (259s earlier).
	a.state.LastListOK = now.Add(-259 * time.Second)

	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("expected SESSDATA fallback to rescue -352, got %v", err)
	}
	if auth.calls != 1 || met.authFallback["ok"] != 1 {
		t.Fatalf("expected 1 auth fallback ok, calls=%d metrics=%+v", auth.calls, met.authFallback)
	}
	if !a.state.LastListOK.Equal(now) {
		t.Fatalf("LastListOK not advanced to rescue time: %v", a.state.LastListOK)
	}
	b, _ := os.ReadFile(filepath.Join(a.Config.Root, "var", "events.log"))
	if !strings.Contains(string(b), `"source":"auth_fallback"`) {
		t.Fatalf("expected list_ok source auth_fallback, got %s", b)
	}
	if len(sent) == 1 && !strings.Contains(sent[0].Link+sent[0].Body, "3001") {
		t.Fatalf("delivered card does not reference 3001: %+v", sent[0])
	}
	if len(sent) != 1 {
		t.Fatalf("expected rescued dynamic to be delivered once, got %d", len(sent))
	}
	// Backoff after a rescued poll resets to the normal interval.
	if w := a.nextWait(nil, 4*time.Minute); w != a.policy().Interval() {
		t.Fatalf("expected backoff reset to interval, got %v", w)
	}
}

func TestRisk352_FallbackRespectsGuardrailsAndUnhealthySESSDATA(t *testing.T) {
	now := time.Date(2027, 1, 1, 19, 42, 20, 0, time.UTC)
	sample := []post{{ID: "3002"}}

	// Cooldown: fallback used 60s ago must not be called again, error propagates.
	anon := &stubListSource{fn: func(int) ([]post, error) { return nil, riskErr352() }}
	auth := &stubListSource{fn: func(int) ([]post, error) { return sample, nil }}
	a, _ := newTestAppForFallback(t, anon, auth, nil, &now)
	a.AuthFallback.lastCall = now.Add(-60 * time.Second)
	if _, err := a.fetchList(context.Background()); err == nil {
		t.Fatal("expected -352 to propagate during fallback cooldown")
	}
	if auth.calls != 0 {
		t.Fatalf("cooldown must block fallback, calls=%d", auth.calls)
	}

	// Circuit open / expired SESSDATA: no fallback.
	for _, status := range []int{SessDataStatusCircuitOpen, SessDataStatusExpired} {
		auth2 := &stubListSource{fn: func(int) ([]post, error) { return sample, nil }}
		a2, _ := newTestAppForFallback(t, anon, auth2, nil, &now)
		a2.AuthFallback.status = status
		if status == SessDataStatusCircuitOpen {
			a2.AuthFallback.circuitOpenUntil = now.Add(time.Hour)
		}
		if _, err := a2.fetchList(context.Background()); err == nil {
			t.Fatalf("status %d: expected error", status)
		}
		if auth2.calls != 0 {
			t.Fatalf("status %d: fallback must not be used, calls=%d", status, auth2.calls)
		}
		if got := a2.capRiskBackoffForFallback(riskErr352(), 5*time.Minute); got != 5*time.Minute {
			t.Fatalf("status %d: unhealthy fallback must not cap backoff, got %v", status, got)
		}
	}

	// No SESSDATA configured at all: unchanged behaviour.
	a3, _ := newTestAppForFallback(t, anon, nil, nil, &now)
	if _, err := a3.fetchList(context.Background()); err == nil {
		t.Fatal("expected error without fallback")
	}

	// Fallback itself fails with risk: original error propagates.
	authFail := &stubListSource{fn: func(int) ([]post, error) { return nil, riskErr352() }}
	a4, _ := newTestAppForFallback(t, anon, authFail, nil, &now)
	if _, err := a4.fetchList(context.Background()); err == nil {
		t.Fatal("expected error when fallback fails")
	}
	if authFail.calls != 1 {
		t.Fatalf("expected fallback attempt, calls=%d", authFail.calls)
	}
	// Fallback returns empty feed.
	authEmpty := &stubListSource{fn: func(int) ([]post, error) {
		return nil, &biliError{Code: -1, Text: "empty", Retry: true, Kind: "empty_feed"}
	}}
	a5, _ := newTestAppForFallback(t, anon, authEmpty, nil, &now)
	if _, err := a5.fetchList(context.Background()); err == nil {
		t.Fatal("expected error when fallback returns empty feed")
	}
}

func TestRisk352_BackoffCappedWhenHealthySESSDATAAvailable(t *testing.T) {
	now := time.Date(2027, 1, 1, 19, 42, 20, 0, time.UTC)
	anon := &stubListSource{fn: func(int) ([]post, error) { return nil, riskErr352() }}
	auth := &stubListSource{fn: func(int) ([]post, error) { return nil, riskErr352() }}
	a, _ := newTestAppForFallback(t, anon, auth, nil, &now)
	a.state.LastListOK = time.Date(2027, 1, 1, 19, 38, 1, 0, time.UTC)

	blind := 4*time.Minute + 46*time.Second
	got := a.capRiskBackoffForFallback(riskErr352(), blind)
	// Remaining until 03:38:01 + 270s = 03:42:31 is 11s, floored to the 30s polite minimum.
	if got != minRiskRescueWait {
		t.Fatalf("expected cap to %v, got %v", minRiskRescueWait, got)
	}
	if blindSpot := now.Add(got).Sub(a.state.LastListOK); blindSpot >= blindSpotCeiling {
		t.Fatalf("next poll would start at blind spot %v >= 300s", blindSpot)
	}

	// Earlier failure: remaining window larger than the minimum is honoured.
	a.state.LastListOK = now.Add(-120 * time.Second)
	if got := a.capRiskBackoffForFallback(riskErr352(), blind); got != 150*time.Second {
		t.Fatalf("expected cap to 150s, got %v", got)
	}
	// Never lengthens a short wait.
	if got := a.capRiskBackoffForFallback(riskErr352(), 60*time.Second); got != 60*time.Second {
		t.Fatalf("cap must not lengthen wait, got %v", got)
	}
	// Non-risk errors and empty_feed are untouched.
	if got := a.capRiskBackoffForFallback(&biliError{Code: -1, Kind: "empty_feed", Retry: true}, blind); got != blind {
		t.Fatalf("empty_feed must not be capped here, got %v", got)
	}
	if got := a.capRiskBackoffForFallback(nil, blind); got != blind {
		t.Fatalf("nil error must not be capped, got %v", got)
	}
	// Unknown last success: unchanged.
	a.state.LastListOK = time.Time{}
	if got := a.capRiskBackoffForFallback(riskErr352(), blind); got != blind {
		t.Fatalf("zero LastListOK must not cap, got %v", got)
	}
	if got := capRiskBackoffWait(blind, time.Time{}, now); got != blind {
		t.Fatalf("zero lastListOK helper, got %v", got)
	}

	// HTTP 412 style risk is capped too.
	a.state.LastListOK = now.Add(-200 * time.Second)
	if got := a.capRiskBackoffForFallback(&biliError{Code: -412, Retry: true, Kind: "rate_limit"}, blind); got != 70*time.Second {
		t.Fatalf("expected 412 cap to 70s, got %v", got)
	}
}

func TestRisk352_SelfHealedRetryNotCountedAsHardRisk(t *testing.T) {
	var feedHits atomic.Int32
	var mode atomic.Int32 // 0: -352 then ok, 1: always -352
	_, bc := newTestBiliServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/x/web-interface/nav"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case strings.Contains(r.URL.Path, "/feed/space"):
			n := feedHits.Add(1)
			if mode.Load() == 1 || n%2 == 1 {
				_, _ = w.Write([]byte(`{"code":-352,"message":"risk"}`))
				return
			}
			_, _ = w.Write(sampleFeedJSON("9001", "Tester", "ok", time.Now().Unix()))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	})
	rec := newRecordingMetrics()
	bc.Metrics = rec
	bc.SessionCooldown = time.Nanosecond

	// 04:29:54 UTC+8: -352, refresh, retry succeeds.
	if _, err := bc.List(context.Background(), 123); err != nil {
		t.Fatalf("expected self-healed list, got %v", err)
	}
	if rec.biliRisks["feed_space:-352"] != 0 {
		t.Fatalf("self-healed -352 must not count as unrecovered hard risk: %v", rec.biliRisks)
	}
	if rec.biliRisks["feed_space:-352_recovered"] != 1 {
		t.Fatalf("expected 1 recovered -352, got %v", rec.biliRisks)
	}

	// Unrecovered: both attempts -352.
	mode.Store(1)
	bc.mu.Lock()
	bc.lastSessionRefresh = time.Time{}
	bc.mu.Unlock()
	if _, err := bc.List(context.Background(), 123); err == nil {
		t.Fatal("expected -352 error")
	}
	if rec.biliRisks["feed_space:-352"] != 1 {
		t.Fatalf("expected 1 unrecovered -352, got %v", rec.biliRisks)
	}

	// Authenticated client (NoRiskRetry) still counts -352 immediately.
	bc.NoRiskRetry = true
	if _, err := bc.List(context.Background(), 123); err == nil {
		t.Fatal("expected -352 error")
	}
	if rec.biliRisks["feed_space:-352"] != 2 {
		t.Fatalf("expected NoRiskRetry -352 counted, got %v", rec.biliRisks)
	}
}
