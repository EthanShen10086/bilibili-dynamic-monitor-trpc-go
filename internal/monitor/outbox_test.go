package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type sliMetricsSpy struct {
	recordingMetrics
	delivery    map[string]int
	outboxDur   map[string][]time.Duration
	depth       map[string]int
	blindSpot   float64
	polls       map[string]int
	mqConnected bool
	mqMessages  map[string]int
}

func newSLIMetricsSpy() *sliMetricsSpy {
	return &sliMetricsSpy{
		recordingMetrics: *newRecordingMetrics(),
		delivery:         map[string]int{},
		outboxDur:        map[string][]time.Duration{},
		depth:            map[string]int{},
		polls:            map[string]int{},
		mqMessages:       map[string]int{},
	}
}

func (m *sliMetricsSpy) IncDelivery(kind, status string) {
	m.mu.Lock()
	m.delivery[kind+":"+status]++
	m.mu.Unlock()
}

func (m *sliMetricsSpy) ObserveOutboxDeliveryDuration(kind string, d time.Duration) {
	m.mu.Lock()
	m.outboxDur[kind] = append(m.outboxDur[kind], d)
	m.mu.Unlock()
}

func (m *sliMetricsSpy) SetOutboxDepth(state string, count int) {
	m.mu.Lock()
	m.depth[state] = count
	m.mu.Unlock()
}

func (m *sliMetricsSpy) SetBlindSpotSeconds(sec float64) {
	m.mu.Lock()
	m.blindSpot = sec
	m.mu.Unlock()
}

func (m *sliMetricsSpy) IncPoll(source, outcome string) {
	m.mu.Lock()
	m.polls[source+":"+outcome]++
	m.mu.Unlock()
}

func (m *sliMetricsSpy) SetMQConnected(connected bool) {
	m.mu.Lock()
	m.mqConnected = connected
	m.mu.Unlock()
}

func (m *sliMetricsSpy) IncMQMessage(direction, status string) {
	m.mu.Lock()
	m.mqMessages[direction+":"+status]++
	m.mu.Unlock()
}

func TestOutboxCrashRecoveryAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	st, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	p1 := post{ID: "9001", Author: "呆咪", Text: "crash recovery pending", PubTS: now.Unix(), Ready: true}
	p2 := post{ID: "9002", Author: "呆咪", Text: "crash recovery delivering", PubTS: now.Unix(), Ready: true}
	for _, p := range []post{p1, p2} {
		if err := st.Save(row{post: p, Hash: fingerprint(p)}); err != nil {
			t.Fatal(err)
		}
		if err := st.EnqueueOutbox("new", p, post{}, now, 3); err != nil {
			t.Fatal(err)
		}
	}
	// Simulate crash mid-delivery: claim p1 so it is left in 'delivering' when DB closes.
	claimed, ok, err := st.ClaimNextOutbox(now)
	if err != nil || !ok || claimed.OpusID != "9001" {
		t.Fatalf("claim failed: ok=%v ev=%+v err=%v", ok, claimed, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Re-open DB after simulated crash and recover stale delivering rows.
	st2, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	recovered, err := st2.RecoverStaleOutbox(now.Add(time.Hour), now.Add(time.Second))
	if err != nil || recovered != 1 {
		t.Fatalf("expected 1 recovered delivering row, got %d (err=%v)", recovered, err)
	}

	var delivered []string
	for {
		ev, found, claimErr := st2.ClaimNextOutbox(now.Add(2 * time.Second))
		if claimErr != nil {
			t.Fatal(claimErr)
		}
		if !found {
			break
		}
		delivered = append(delivered, ev.OpusID)
		if err := st2.MarkOutboxDelivered(ev, fingerprint(ev.Current), "", now.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if len(delivered) != 2 || delivered[0] != "9001" || delivered[1] != "9002" {
		t.Fatalf("expected [9001 9002] delivered, got %v", delivered)
	}

	// Idempotency: re-enqueuing an already-delivered event_key must be a no-op.
	if err := st2.EnqueueOutbox("new", p1, post{}, now.Add(3*time.Second), 3); err != nil {
		t.Fatal(err)
	}
	pending, delivering, dlq, err := st2.OutboxCounts()
	if err != nil {
		t.Fatal(err)
	}
	if pending != 0 || delivering != 0 || dlq != 0 {
		t.Fatalf("expected 0/0/0 after idempotent re-enqueue, got %d/%d/%d", pending, delivering, dlq)
	}
}

func TestOutboxAsyncWorkerNonBlockingRetryAndDeadLetter(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}

	var mode atomic.Int32 // 0=429, 1=500, 2=200, 3=always 500
	var slowDelay atomic.Int64
	slowDelay.Store(int64(250 * time.Millisecond))
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d := time.Duration(slowDelay.Load()); d > 0 {
			time.Sleep(d)
		}
		n := attempts.Add(1)
		switch mode.Load() {
		case 0:
			if n == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"code":9499,"msg":"rate limited"}`))
				return
			}
			if n == 2 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("upstream 500 SESSDATA=leaked_value_123"))
				return
			}
			_, _ = w.Write([]byte(`{"code":0}`))
		case 3:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("permanent error SESSDATA=supersecret999"))
		}
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	curTime := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	src := &memSource{
		items: []post{{ID: "9101", Author: "呆咪", Summary: "async ok", Text: "async ok", PubTS: curTime.Unix(), Ready: true}},
	}
	spy := newSLIMetricsSpy()
	a := &app{
		Config: Config{
			Root: dir, Mid: 322005137, DisplayName: "呆咪",
			Interval: time.Minute, DetailRefreshCount: 3, DetailRefreshEvery: time.Hour,
			Webhook: srv.URL,
		},
		Store:              st,
		Source:             src,
		Send:               feishu{Webhook: srv.URL, HTTP: srv.Client()},
		Now:                nowFn,
		AsyncDelivery:      true,
		OutboxMaxAttempts:  3,
		OutboxBaseBackoff:  10 * time.Millisecond,
		OutboxMaxBackoff:   50 * time.Millisecond,
		OutboxPollInterval: 15 * time.Millisecond,
		OutboxSendTimeout:  2 * time.Second,
	}
	a.setMetrics(spy)

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.runOutboxWorker(workerCtx)
	}()
	defer func() {
		cancelWorker()
		wg.Wait()
	}()

	// Non-blocking poller proof: Feishu sleeps 250ms, Poll() must finish well under 120ms.
	pollStart := time.Now()
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("async Poll failed: %v", err)
	}
	if elapsed := time.Since(pollStart); elapsed > 120*time.Millisecond {
		t.Fatalf("Poll() blocked on slow Feishu delivery: took %s", elapsed)
	}

	// Speed up webhook and advance virtual clock so retries 1 (429) -> 2 (500) -> 3 (200) complete.
	slowDelay.Store(0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		advance(1 * time.Second)
		a.signalOutbox()
		p, d, dlq, _ := st.OutboxCounts()
		if p == 0 && d == 0 && dlq == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	p, d, dlq, _ := st.OutboxCounts()
	if p != 0 || d != 0 || dlq != 0 {
		t.Fatalf("expected 9101 delivered after retries, got pending=%d delivering=%d dlq=%d", p, d, dlq)
	}
	spy.mu.Lock()
	if spy.delivery["new:retry"] < 2 || spy.delivery["new:delivered"] != 1 {
		t.Fatalf("unexpected delivery metrics: %+v", spy.delivery)
	}
	spy.mu.Unlock()

	// Now force permanent 500s -> must move to dead_letter after 3 attempts and redact secrets.
	mode.Store(3)
	src.items = append([]post{{ID: "9102", Author: "呆咪", Summary: "dlq test", Text: "dlq test", PubTS: nowFn().Unix(), Ready: true}}, src.items...)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("Poll for dlq item failed: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		advance(1 * time.Second)
		a.signalOutbox()
		_, _, dlq, _ = st.OutboxCounts()
		if dlq == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	_, _, dlq, _ = st.OutboxCounts()
	if dlq != 1 {
		t.Fatalf("expected 1 dead_letter event, got %d", dlq)
	}
	dlqRows, err := st.OutboxByStatus(outboxStatusDeadLetter)
	if err != nil || len(dlqRows) != 1 {
		t.Fatalf("expected 1 dead_letter row, got %d err=%v", len(dlqRows), err)
	}
	if strings.Contains(dlqRows[0].LastError, "supersecret999") {
		t.Fatalf("dead_letter last_error leaked secret: %q", dlqRows[0].LastError)
	}
	spy.mu.Lock()
	if spy.delivery["new:dead_letter"] != 1 || spy.depth[outboxStatusDeadLetter] != 1 {
		t.Fatalf("unexpected dead_letter metrics: delivery=%+v depth=%+v", spy.delivery, spy.depth)
	}
	spy.mu.Unlock()
}

func TestOutboxLegacyTableMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	st, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Seed legacy outbox table directly.
	_, err = st.db.Exec(`INSERT INTO outbox (opus_id, kind, current, previous) VALUES ('777', 'new', '{"ID":"777","Text":"legacy item"}', '{}')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	pending, _, _, err := st2.OutboxCounts()
	if err != nil || pending != 1 {
		t.Fatalf("expected 1 migrated pending outbox_event, got %d err=%v", pending, err)
	}
	var legacyCount int
	if err := st2.db.QueryRow(`SELECT COUNT(1) FROM outbox`).Scan(&legacyCount); err != nil || legacyCount != 0 {
		t.Fatalf("expected legacy outbox drained, got %d err=%v", legacyCount, err)
	}
}

func TestOutboxDeliveryDurationObserved(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer feishuSrv.Close()

	createdAt := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	nowVal := createdAt
	spy := newSLIMetricsSpy()
	a := &app{
		Config:  Config{Root: dir, Mid: 322005137, DisplayName: "呆咪", Webhook: feishuSrv.URL},
		Store:   st,
		Send:    feishu{Webhook: feishuSrv.URL},
		Metrics: spy,
		Now:     func() time.Time { return nowVal },
	}
	p := post{ID: "9501", Author: "呆咪", Text: "latency check", PubTS: createdAt.Unix(), Ready: true}
	if err := st.Save(row{post: p, Hash: fingerprint(p)}); err != nil {
		t.Fatal(err)
	}
	if err := a.enqueue("new", p, post{}); err != nil {
		t.Fatal(err)
	}
	ev, ok, err := st.ClaimNextOutbox(nowVal)
	if err != nil || !ok {
		t.Fatalf("claim outbox: ok=%v err=%v", ok, err)
	}
	nowVal = createdAt.Add(3 * time.Second)
	if err := a.deliverOutboxEvent(context.Background(), ev); err != nil {
		t.Fatalf("deliver outbox: %v", err)
	}
	spy.mu.Lock()
	durs := spy.outboxDur["new"]
	spy.mu.Unlock()
	if len(durs) != 1 || durs[0] != 3*time.Second {
		t.Fatalf("expected 1 outbox duration of 3s, got %v", durs)
	}
}
