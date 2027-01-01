package monitor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type recordingMetrics struct {
	mu                   sync.Mutex
	publishToPush        int
	pollCount            int
	biliAPICalls         map[string]int
	biliRisks            map[string]int
	lastBackoff          time.Duration
	lastAdaptiveInterval time.Duration
	policyAdvisory       map[string]bool
	feishuCalls          map[string]int
	imageCache           map[string]int
	authFallback         map[string]int
	sessdataRefresh      map[string]int
	sessdataStatus       int
}

func newRecordingMetrics() *recordingMetrics {
	return &recordingMetrics{
		biliAPICalls:    map[string]int{},
		biliRisks:       map[string]int{},
		policyAdvisory:  map[string]bool{},
		feishuCalls:     map[string]int{},
		imageCache:      map[string]int{},
		authFallback:    map[string]int{},
		sessdataRefresh: map[string]int{},
	}
}

func (m *recordingMetrics) ObservePublishToPush(_, _ string, _ time.Duration) {
	m.mu.Lock()
	m.publishToPush++
	m.mu.Unlock()
}

func (m *recordingMetrics) ObservePollDuration(_ time.Duration) {
	m.mu.Lock()
	m.pollCount++
	m.mu.Unlock()
}

func (m *recordingMetrics) ObserveBiliAPI(endpoint, outcome string, _ time.Duration) {
	m.mu.Lock()
	m.biliAPICalls[endpoint+":"+outcome]++
	m.mu.Unlock()
}

func (m *recordingMetrics) IncBiliRiskEvent(endpoint, code string) {
	m.mu.Lock()
	m.biliRisks[endpoint+":"+code]++
	m.mu.Unlock()
}

func (m *recordingMetrics) SetBiliRiskBackoff(d time.Duration) {
	m.mu.Lock()
	m.lastBackoff = d
	m.mu.Unlock()
}

func (m *recordingMetrics) SetAdaptiveInterval(d time.Duration) {
	m.mu.Lock()
	m.lastAdaptiveInterval = d
	m.mu.Unlock()
}

func (m *recordingMetrics) SetPolicyAdvisory(reason string, active bool) {
	m.mu.Lock()
	m.policyAdvisory[reason] = active
	m.mu.Unlock()
}

func (m *recordingMetrics) ObserveFeishu(op, outcome string, _ time.Duration) {
	m.mu.Lock()
	m.feishuCalls[op+":"+outcome]++
	m.mu.Unlock()
}

func (m *recordingMetrics) IncDelivery(_, _ string)                                 {}
func (m *recordingMetrics) ObserveOutboxDeliveryDuration(_ string, _ time.Duration) {}
func (m *recordingMetrics) SetOutboxDepth(_ string, _ int)                          {}
func (m *recordingMetrics) SetBlindSpotSeconds(_ float64)                           {}
func (m *recordingMetrics) IncPoll(_, _ string)                                     {}
func (m *recordingMetrics) SetMQConnected(_ bool)                                   {}
func (m *recordingMetrics) IncMQMessage(_, _ string)                                {}

func (m *recordingMetrics) IncImageCache(result string) {
	m.mu.Lock()
	m.imageCache[result]++
	m.mu.Unlock()
}

func (m *recordingMetrics) IncAuthFallback(result string) {
	m.mu.Lock()
	m.authFallback[result]++
	m.mu.Unlock()
}

func (m *recordingMetrics) SetSessDataStatus(status int) {
	m.mu.Lock()
	m.sessdataStatus = status
	m.mu.Unlock()
}

func (m *recordingMetrics) IncSessDataRefresh(result string) {
	m.mu.Lock()
	if m.sessdataRefresh == nil {
		m.sessdataRefresh = make(map[string]int)
	}
	m.sessdataRefresh[result]++
	m.mu.Unlock()
}

type fiSource struct {
	list []post
}

func (s *fiSource) List(_ context.Context, _ int64) ([]post, error) {
	return s.list, nil
}

func (s *fiSource) Detail(_ context.Context, id string) (post, error) {
	for _, p := range s.list {
		if p.ID == id {
			return p, nil
		}
	}
	return post{ID: id}, nil
}

func (s *fiSource) Pin(_ context.Context, _ int, _ string) (pinInfo, bool, error) {
	return pinInfo{}, false, nil
}

type fiSender struct {
	fn func(card) error
}

func (s fiSender) Send(_ context.Context, c card) error {
	return s.fn(c)
}

type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = rt.target.Scheme
	cloned.URL.Host = rt.target.Host
	return rt.base.RoundTrip(cloned)
}

func newTestBiliServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *biliClient) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := newBiliClient("test-buvid", "")
	client.HTTP = &http.Client{
		Timeout:   5 * time.Second,
		Transport: &rewriteTransport{target: u, base: srv.Client().Transport},
	}
	return srv, client
}

func sampleFeedJSON(id, author, text string, pubTS int64) []byte {
	payload := map[string]any{
		"code": 0,
		"data": map[string]any{
			"items": []any{
				map[string]any{
					"id_str": id,
					"type":   "DYNAMIC_TYPE_WORD",
					"modules": map[string]any{
						"module_author": map[string]any{
							"name":   author,
							"pub_ts": pubTS,
						},
						"module_dynamic": map[string]any{
							"desc": map[string]any{"text": text},
						},
					},
				},
			},
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

func TestFaultInjectionBiliRiskControlAndEmptyFeed(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var mode atomic.Int32 // 0=ok, 1=empty_feed, 2=http_412, 3=api_-352

	_, bc := newTestBiliServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/x/web-interface/nav" {
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
			return
		}
		if r.URL.Path == "/x/polymer/web-dynamic/v1/opus/detail" {
			_, _ = w.Write([]byte(`{"code":0,"data":{"item":{"id_str":"9001","modules":[{"module_type":"MODULE_TYPE_AUTHOR","module_author":{"name":"Tester"}},{"module_type":"MODULE_TYPE_CONTENT","module_content":{"paragraphs":[{"para_type":1,"text":{"nodes":[{"type":"TEXT_NODE_TYPE_WORD","word":{"words":"initial post"}}]}}]}}]}}}`))
			return
		}
		switch mode.Load() {
		case 0:
			_, _ = w.Write(sampleFeedJSON("9001", "Tester", "initial post", now.Add(-10*time.Second).Unix()))
		case 1:
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[]}}`))
		case 2:
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = w.Write([]byte(`{"code":-412}`))
		case 3:
			_, _ = w.Write([]byte(`{"code":-352,"message":"风控校验失败"}`))
		}
	})

	var sentCards []card
	rec := newRecordingMetrics()
	st, err := openStore(filepath.Join(dir, "var", "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	a := &app{
		Config: Config{Root: dir, Mid: 123, Interval: time.Minute, Webhook: "https://example.invalid/hook", DetailRefreshCount: 5, DetailRefreshEvery: time.Hour},
		Store:  st,
		Source: bc,
		Send:   fiSender{fn: func(c card) error { sentCards = append(sentCards, c); return nil }},
		Now:    func() time.Time { return now },
	}
	a.setMetrics(rec)

	// Poll 1: normal initial feed -> 1 card delivered
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("initial poll failed: %v", err)
	}
	a.note(nil, a.Config.Interval)
	if len(sentCards) != 1 {
		t.Fatalf("expected 1 sent card, got %d", len(sentCards))
	}

	// Poll 2: empty_feed soft risk control -> records empty_feed, no backoff growth, no state corruption
	mode.Store(1)
	err = a.Poll(context.Background())
	if err == nil {
		t.Fatal("expected empty_feed error")
	}
	wait := a.nextWait(err, a.Config.Interval)
	a.note(err, wait)
	if rec.biliRisks["feed_space:empty_feed"] != 1 {
		t.Fatalf("expected empty_feed risk=1, got %v", rec.biliRisks)
	}
	if wait != 75*time.Second {
		t.Fatalf("empty_feed should use bounded 75s cooldown, got %v", wait)
	}

	// Poll 3: HTTP 412 -> records 412 risk and triggers exponential backoff
	mode.Store(2)
	err = a.Poll(context.Background())
	if err == nil {
		t.Fatal("expected HTTP 412 error")
	}
	wait = a.nextWait(err, wait)
	a.note(err, wait)
	if rec.biliRisks["feed_space:412"] != 1 {
		t.Fatalf("expected 412 risk=1, got %v", rec.biliRisks)
	}
	if rec.lastBackoff <= a.Config.Interval {
		t.Fatalf("expected backoff > interval, got %v", rec.lastBackoff)
	}

	// Poll 4: API -352 -> records -352 risk (2 attempts inside signed()) and grows backoff further
	mode.Store(3)
	err = a.Poll(context.Background())
	if err == nil {
		t.Fatal("expected API -352 error")
	}
	wait = a.nextWait(err, wait)
	a.note(err, wait)
	if rec.biliRisks["feed_space:-352"] < 1 {
		t.Fatalf("expected -352 risk >= 1, got %v", rec.biliRisks)
	}
	if rec.lastBackoff != 5*a.Config.Interval {
		t.Fatalf("expected 5m backoff, got %v", rec.lastBackoff)
	}

	// Poll 5: recovery -> backoff resets to 0, zero false edit cards
	mode.Store(0)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("recovery poll failed: %v", err)
	}
	wait = a.nextWait(nil, wait)
	a.note(nil, wait)
	if rec.lastBackoff != 0 {
		t.Fatalf("expected backoff reset to 0, got %v", rec.lastBackoff)
	}
	if len(sentCards) != 1 {
		t.Fatalf("expected zero false edits after recovery, got %d total cards", len(sentCards))
	}
	if rec.publishToPush != 1 {
		t.Fatalf("expected publishToPush=1, got %d", rec.publishToPush)
	}
}

func TestFaultInjectionFeishuTimeoutAnd500RetryNoDuplicates(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)
	var phase atomic.Int32 // 0=timeout, 1=http500, 2=ok
	var okDeliveries atomic.Int32

	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch phase.Load() {
		case 0:
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusGatewayTimeout)
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":500}`))
		case 2:
			okDeliveries.Add(1)
			_, _ = w.Write([]byte(`{"code":0}`))
		}
	}))
	defer hookSrv.Close()

	st, err := openStore(filepath.Join(dir, "var", "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	src := &fiSource{
		list: []post{{ID: "8001", Author: "Tester", Summary: "hello", Text: "hello", Ready: true, PubTS: now.Add(-5 * time.Second).Unix()}},
	}
	rec := newRecordingMetrics()
	a := &app{
		Config: Config{Root: dir, Mid: 123, Interval: time.Minute, Webhook: hookSrv.URL, DetailRefreshCount: 5, DetailRefreshEvery: time.Hour},
		Store:  st,
		Source: src,
		Send:   feishu{Webhook: hookSrv.URL, HTTP: &http.Client{Timeout: 50 * time.Millisecond}},
		Now:    func() time.Time { return now },
	}
	a.setMetrics(rec)

	// Attempt 1: timeout -> remains pending in SQLite outbox
	if err := a.Poll(context.Background()); err == nil {
		t.Fatal("expected timeout error")
	}
	if n, _ := st.Pending(); n != 1 {
		t.Fatalf("expected 1 pending job after timeout, got %d", n)
	}

	// Attempt 2: HTTP 500 -> still 1 pending job
	phase.Store(1)
	if err := a.Poll(context.Background()); err == nil {
		t.Fatal("expected HTTP 500 error")
	}
	if n, _ := st.Pending(); n != 1 {
		t.Fatalf("expected 1 pending job after 500, got %d", n)
	}

	// Attempt 3: Feishu recovers -> delivered once, outbox drained
	phase.Store(2)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("expected delivery on retry, got: %v", err)
	}
	if n, _ := st.Pending(); n != 0 {
		t.Fatalf("expected 0 pending jobs after ack, got %d", n)
	}
	// Attempt 4: subsequent poll -> zero duplicate pushes
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("subsequent poll failed: %v", err)
	}
	if okDeliveries.Load() != 1 {
		t.Fatalf("expected exactly 1 delivery, got %d", okDeliveries.Load())
	}
	if rec.feishuCalls["webhook:error"] != 2 || rec.feishuCalls["webhook:ok"] != 1 {
		t.Fatalf("unexpected feishu metric counts: %v", rec.feishuCalls)
	}
}

func TestFaultInjectionCrashRestartDrainsOutboxOnce(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "var", "monitor.db")
	now := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)

	posts := []post{
		{ID: "7001", Author: "Tester", Summary: "already sent", Text: "already sent", Ready: true, PubTS: now.Add(-30 * time.Second).Unix()},
		{ID: "7002", Author: "Tester", Summary: "pending across crash", Text: "pending across crash", Ready: true, PubTS: now.Add(-5 * time.Second).Unix()},
	}

	var sentIDs []string
	// Instance 1: delivers 7001, fails on 7002 (simulating crash before ack)
	st1, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	a1 := &app{
		Config: Config{Root: dir, Mid: 123, Interval: time.Minute, Webhook: "https://example.invalid/hook", DetailRefreshCount: 5, DetailRefreshEvery: time.Hour},
		Store:  st1,
		Source: &fiSource{list: posts},
		Send: fiSender{fn: func(c card) error {
			if len(sentIDs) == 1 {
				return context.DeadlineExceeded
			}
			sentIDs = append(sentIDs, c.Link)
			return nil
		}},
		Now: func() time.Time { return now },
	}
	if err := a1.Poll(context.Background()); err == nil {
		t.Fatal("expected simulated failure on second card")
	}
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}

	// Instance 2: reopens same SQLite DB after simulated crash
	st2, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.Close() }()
	a2 := &app{
		Config: Config{Root: dir, Mid: 123, Interval: time.Minute, Webhook: "https://example.invalid/hook", DetailRefreshCount: 5, DetailRefreshEvery: time.Hour},
		Store:  st2,
		Source: &fiSource{list: posts},
		Send:   fiSender{fn: func(c card) error { sentIDs = append(sentIDs, c.Link); return nil }},
		Now:    func() time.Time { return now.Add(time.Minute) },
	}
	if err := a2.Poll(context.Background()); err != nil {
		t.Fatalf("restart poll failed: %v", err)
	}
	if err := a2.Poll(context.Background()); err != nil {
		t.Fatalf("post-recovery poll failed: %v", err)
	}
	if len(sentIDs) != 2 {
		t.Fatalf("expected exactly 2 total deliveries (zero missed, zero duplicates), got %d: %v", len(sentIDs), sentIDs)
	}
	if n, _ := st2.Pending(); n != 0 {
		t.Fatalf("expected 0 pending jobs after restart drain, got %d", n)
	}
	if count, _ := st2.Count(); count != 2 {
		t.Fatalf("expected 2 tracked dynamics preserved, got %d", count)
	}
}
