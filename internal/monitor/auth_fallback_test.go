package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type stubListSource struct {
	calls int
	fn    func(call int) ([]post, error)
}

func (s *stubListSource) List(_ context.Context, _ int64) ([]post, error) {
	s.calls++
	return s.fn(s.calls)
}

func (s *stubListSource) Detail(_ context.Context, id string) (post, error) {
	return post{ID: id}, nil
}

func (s *stubListSource) Pin(_ context.Context, _ int, _ string) (pinInfo, bool, error) {
	return pinInfo{}, false, nil
}

func newTestAppForFallback(t *testing.T, anon, auth source, checker cookieInfoChecker, now *time.Time) (*app, *recordingMetrics) {
	t.Helper()
	root := t.TempDir()
	st, err := openStore(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatalf("set bootstrapped: %v", err)
	}
	if err := st.SetMeta("recent_kept", "1"); err != nil {
		t.Fatalf("set recent_kept: %v", err)
	}
	nowFn := func() time.Time { return *now }
	met := newRecordingMetrics()
	a := &app{
		Config: Config{
			Root:     root,
			Mid:      322005137,
			Interval: 60 * time.Second,
		},
		Store:  st,
		Source: anon,
		AuthFallback: newAuthFallbackManager(auth, checker, nowFn, func(event string, details map[string]any) {
			Event(root, event, details)
		}),
		Now: nowFn,
	}
	a.setMetrics(met)
	return a, met
}

func TestAuthFallback_AnonymousFirstWhenHealthy(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	sample := []post{{ID: "1001", Author: "tester", Summary: "hello"}}
	anon := &stubListSource{fn: func(int) ([]post, error) { return sample, nil }}
	auth := &stubListSource{fn: func(int) ([]post, error) { return sample, nil }}
	a, _ := newTestAppForFallback(t, anon, auth, nil, &now)

	items, err := a.fetchList(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 || items[0].ID != "1001" {
		t.Fatalf("unexpected items: %+v", items)
	}
	if anon.calls != 1 {
		t.Fatalf("expected 1 anonymous call, got %d", anon.calls)
	}
	if auth.calls != 0 {
		t.Fatalf("expected 0 auth calls when anonymous succeeds, got %d", auth.calls)
	}
}

func TestAuthFallback_TriggersOnConsecutiveEmptyFeedAndStaleWindow(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	emptyErr := &biliError{Code: -1, Text: "empty", Retry: true, Kind: "empty_feed"}
	sample := []post{{ID: "2001", Author: "tester", Summary: "recovered"}}
	anon := &stubListSource{fn: func(int) ([]post, error) { return nil, emptyErr }}
	auth := &stubListSource{fn: func(int) ([]post, error) { return sample, nil }}
	a, met := newTestAppForFallback(t, anon, auth, nil, &now)
	a.state.LastListOK = now.Add(-60 * time.Second)

	// 1st empty_feed (<2 streak and <150s stale) must NOT call auth.
	if _, err := a.fetchList(context.Background()); err == nil {
		t.Fatal("expected first empty_feed error")
	}
	if auth.calls != 0 {
		t.Fatalf("expected 0 auth calls on first empty_feed, got %d", auth.calls)
	}

	// 2nd consecutive empty_feed triggers auth fallback.
	now = now.Add(60 * time.Second)
	items, err := a.fetchList(context.Background())
	if err != nil {
		t.Fatalf("expected fallback recovery, got %v", err)
	}
	if len(items) != 1 || items[0].ID != "2001" {
		t.Fatalf("unexpected fallback items: %+v", items)
	}
	if auth.calls != 1 || met.authFallback["ok"] != 1 {
		t.Fatalf("expected 1 auth fallback ok, got calls=%d metrics=%+v", auth.calls, met.authFallback)
	}

	// Stale window (>=150s since LastListOK) triggers even on 1st empty_feed after cooldown.
	now = now.Add(200 * time.Second)
	a.state.LastListOK = now.Add(-160 * time.Second)
	items, err = a.fetchList(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatalf("expected stale-window fallback recovery, err=%v len=%d", err, len(items))
	}
	if auth.calls != 2 {
		t.Fatalf("expected 2 auth calls, got %d", auth.calls)
	}
}

func TestAuthFallback_EnforcesCooldownAndHourlyBudget(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	sample := []post{{ID: "3001"}}
	auth := &stubListSource{fn: func(int) ([]post, error) { return sample, nil }}
	met := newRecordingMetrics()
	mgr := newAuthFallbackManager(auth, nil, func() time.Time { return now }, nil)
	mgr.SetMetrics(met)

	// First call succeeds.
	if _, out, err := mgr.TryList(context.Background(), 322005137); err != nil || out != "ok" {
		t.Fatalf("first call failed: err=%v out=%s", err, out)
	}

	// Within 180s cooldown -> skipped.
	now = now.Add(179 * time.Second)
	if _, out, _ := mgr.TryList(context.Background(), 322005137); out != "cooldown_skipped" {
		t.Fatalf("expected cooldown_skipped, got %s", out)
	}
	if auth.calls != 1 {
		t.Fatalf("cooldown violation: auth.calls=%d", auth.calls)
	}

	// Exhaust remaining 11 calls within the hour (each >=180s apart).
	for i := 0; i < 11; i++ {
		now = now.Add(200 * time.Second)
		if _, out, err := mgr.TryList(context.Background(), 322005137); err != nil || out != "ok" {
			t.Fatalf("call %d failed: err=%v out=%s", i+2, err, out)
		}
	}
	if auth.calls != 12 {
		t.Fatalf("expected 12 calls, got %d", auth.calls)
	}

	// 13th call inside the same rolling 60m window -> budget_skipped.
	now = now.Add(200 * time.Second)
	if _, out, _ := mgr.TryList(context.Background(), 322005137); out != "budget_skipped" {
		t.Fatalf("expected budget_skipped, got %s", out)
	}
	if auth.calls != 12 || met.authFallback["budget_skipped"] != 1 {
		t.Fatalf("budget guard failed: calls=%d metrics=%+v", auth.calls, met.authFallback)
	}

	// After rolling 1h window passes from the earliest call, budget recovers.
	now = now.Add(30 * time.Minute)
	if _, out, err := mgr.TryList(context.Background(), 322005137); err != nil || out != "ok" {
		t.Fatalf("expected budget recovery after 1h window, err=%v out=%s", err, out)
	}
}

func TestAuthFallback_CircuitBreakerOnExpiredAndRiskCodes(t *testing.T) {
	cases := []struct {
		name           string
		err            error
		wantOutcome    string
		wantStatus     int
		wantOpenWindow time.Duration
	}{
		{
			name:           "expired_-101",
			err:            &biliError{Code: -101, Text: "not logged in"},
			wantOutcome:    "expired",
			wantStatus:     SessDataStatusExpired,
			wantOpenWindow: authCircuitOpenExpired,
		},
		{
			name:           "risk_-352",
			err:            &biliError{Code: -352, Text: "risk control", Retry: true},
			wantOutcome:    "risk_blocked",
			wantStatus:     SessDataStatusCircuitOpen,
			wantOpenWindow: authCircuitOpenRisk,
		},
		{
			name:           "risk_http_412",
			err:            &biliError{Code: -http.StatusPreconditionFailed, Text: "412", Retry: true},
			wantOutcome:    "risk_blocked",
			wantStatus:     SessDataStatusCircuitOpen,
			wantOpenWindow: authCircuitOpenRisk,
		},
		{
			name:           "risk_http_403",
			err:            &biliError{Code: -http.StatusForbidden, Text: "403", Retry: true},
			wantOutcome:    "risk_blocked",
			wantStatus:     SessDataStatusCircuitOpen,
			wantOpenWindow: authCircuitOpenRisk,
		},
		{
			name:           "risk_http_429",
			err:            &biliError{Code: -http.StatusTooManyRequests, Text: "429", Retry: true},
			wantOutcome:    "risk_blocked",
			wantStatus:     SessDataStatusCircuitOpen,
			wantOpenWindow: authCircuitOpenRisk,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
			auth := &stubListSource{fn: func(int) ([]post, error) { return nil, tc.err }}
			met := newRecordingMetrics()
			mgr := newAuthFallbackManager(auth, nil, func() time.Time { return now }, nil)
			mgr.SetMetrics(met)

			_, out, err := mgr.TryList(context.Background(), 322005137)
			if err == nil || out != tc.wantOutcome {
				t.Fatalf("got err=%v out=%s, want outcome=%s", err, out, tc.wantOutcome)
			}
			if mgr.Status() != tc.wantStatus || met.sessdataStatus != tc.wantStatus {
				t.Fatalf("status=%d metric=%d, want %d", mgr.Status(), met.sessdataStatus, tc.wantStatus)
			}

			// While circuit is open (even after normal cooldown), auth must NOT be called.
			now = now.Add(10 * time.Minute)
			_, out, _ = mgr.TryList(context.Background(), 322005137)
			if out != "circuit_open" || auth.calls != 1 {
				t.Fatalf("expected circuit_open with 1 total call, got out=%s calls=%d", out, auth.calls)
			}

			// Still open just before expiry.
			now = now.Add(tc.wantOpenWindow - 11*time.Minute)
			_, out, _ = mgr.TryList(context.Background(), 322005137)
			if out != "circuit_open" || auth.calls != 1 {
				t.Fatalf("expected circuit still open, got out=%s calls=%d", out, auth.calls)
			}
		})
	}
}

func TestAuthFallback_NoRiskRetryOnAuthClient(t *testing.T) {
	var feedHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/x/web-interface/nav"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case strings.Contains(r.URL.Path, "/feed/space"):
			feedHits.Add(1)
			_, _ = w.Write([]byte(`{"code":-352,"message":"risk"}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer srv.Close()

	auth := newBiliClient("valid-buvid-3", "super-secret-sessdata-value")
	auth.Buvid4 = "valid-buvid-4"
	auth.biliTicket = "valid-ticket"
	auth.ticketExpiry = time.Now().Add(time.Hour)
	auth.spiExpiry = time.Now().Add(time.Hour)
	auth.NoRiskRetry = true
	auth.HTTP = srv.Client()
	auth.HTTP.Transport = rewriteHostTransport{base: srv.Client().Transport, target: srv.URL}

	_, err := auth.List(context.Background(), 322005137)
	if err == nil {
		t.Fatal("expected -352 error")
	}
	if hits := feedHits.Load(); hits != 1 {
		t.Fatalf("authenticated client must NEVER retry on -352; got %d hits", hits)
	}
}

func TestAuthFallback_CookieJarIsolationAndZeroSecretLeak(t *testing.T) {
	const secret = "SESSDATA_TOP_SECRET_99999"
	anon := newBiliClient("buvid3-shared", "")
	auth := newBiliClient("buvid3-shared", secret)
	anon.syncJarCookies()
	auth.syncJarCookies()

	for _, ck := range anon.HTTP.Jar.Cookies(biliAPIOriginURL) {
		if ck.Name == "SESSDATA" || strings.Contains(ck.Value, secret) {
			t.Fatalf("anonymous jar leaked SESSDATA cookie: %s", ck.Name)
		}
	}
	foundAuth := false
	for _, ck := range auth.HTTP.Jar.Cookies(biliAPIOriginURL) {
		if ck.Name == "SESSDATA" {
			foundAuth = true
		}
	}
	if !foundAuth {
		t.Fatal("authenticated jar missing SESSDATA cookie")
	}
	foundPassport := false
	for _, ck := range auth.HTTP.Jar.Cookies(biliPassportOriginURL) {
		if ck.Name == "SESSDATA" {
			foundPassport = true
		}
	}
	if !foundPassport {
		t.Fatal("authenticated jar missing SESSDATA cookie for passport.bilibili.com")
	}
	for _, ck := range anon.HTTP.Jar.Cookies(biliPassportOriginURL) {
		if ck.Name == "SESSDATA" || strings.Contains(ck.Value, secret) {
			t.Fatalf("anonymous passport jar leaked SESSDATA cookie: %s", ck.Name)
		}
	}

	// Verify error/event redaction never writes SESSDATA value to events.log.
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	emptyErr := &biliError{Code: -1, Text: "empty", Retry: true, Kind: "empty_feed"}
	authErr := &biliError{Code: -101, Text: "auth failed with SESSDATA=" + secret}
	anonStub := &stubListSource{fn: func(int) ([]post, error) { return nil, emptyErr }}
	authStub := &stubListSource{fn: func(int) ([]post, error) { return nil, authErr }}
	a, _ := newTestAppForFallback(t, anonStub, authStub, nil, &now)
	a.state.LastListOK = now.Add(-200 * time.Second)
	_, _ = a.fetchList(context.Background())

	logBytes, err := os.ReadFile(filepath.Join(a.Config.Root, "var", "events.log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read events.log: %v", err)
	}
	if strings.Contains(string(logBytes), secret) {
		t.Fatal("SESSDATA leaked into events.log")
	}
}

func TestAuthFallback_SessionHealthCheck(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	var checks int
	nextRes := cookieInfoResult{Code: 0, Refresh: false}
	checker := func(context.Context) (cookieInfoResult, error) {
		checks++
		return nextRes, nil
	}
	met := newRecordingMetrics()
	mgr := newAuthFallbackManager(&stubListSource{}, checker, func() time.Time { return now }, nil)
	mgr.SetMetrics(met)

	// Startup check runs immediately -> valid (1).
	mgr.MaybeCheckHealth(context.Background())
	if checks != 1 || mgr.Status() != SessDataStatusValid || met.sessdataStatus != SessDataStatusValid {
		t.Fatalf("startup health check failed: checks=%d status=%d metric=%d", checks, mgr.Status(), met.sessdataStatus)
	}

	// Within 12h -> throttled (no second call).
	now = now.Add(6 * time.Hour)
	mgr.MaybeCheckHealth(context.Background())
	if checks != 1 {
		t.Fatalf("expected 12h throttle, got %d checks", checks)
	}

	// After 12h -> refresh recommended (2).
	now = now.Add(6 * time.Hour)
	nextRes = cookieInfoResult{Code: 0, Refresh: true}
	mgr.MaybeCheckHealth(context.Background())
	if checks != 2 || mgr.Status() != SessDataStatusRefreshRecommended {
		t.Fatalf("expected refresh_recommended, checks=%d status=%d", checks, mgr.Status())
	}

	// After another 12h -> -101 expired (-1) and trips circuit.
	now = now.Add(12 * time.Hour)
	nextRes = cookieInfoResult{Code: -101}
	mgr.MaybeCheckHealth(context.Background())
	if checks != 3 || mgr.Status() != SessDataStatusExpired {
		t.Fatalf("expected expired (-1), checks=%d status=%d", checks, mgr.Status())
	}

	// Unconfigured manager reports 0.
	unconf := newAuthFallbackManager(nil, nil, func() time.Time { return now }, nil)
	unconf.SetMetrics(met)
	unconf.MaybeCheckHealth(context.Background())
	if unconf.Status() != SessDataStatusUnconfigured || met.sessdataStatus != SessDataStatusUnconfigured {
		t.Fatalf("expected unconfigured (0), status=%d metric=%d", unconf.Status(), met.sessdataStatus)
	}
}

type rewriteHostTransport struct {
	base   http.RoundTripper
	target string
}

func (t rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "https"
	clone.URL.Host = strings.TrimPrefix(t.target, "https://")
	return t.base.RoundTrip(clone)
}
