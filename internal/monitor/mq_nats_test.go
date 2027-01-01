package monitor

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

func startEmbeddedNATS(t *testing.T, storeDir string, port int) (*natsserver.Server, string) {
	t.Helper()
	opts := &natsserver.Options{
		Host:      "127.0.0.1",
		Port:      port,
		JetStream: true,
		StoreDir:  storeDir,
		NoLog:     true,
		NoSigs:    true,
	}
	srv, err := natsserver.NewServer(opts)
	if err != nil {
		t.Fatalf("new embedded nats server: %v", err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(5 * time.Second) {
		srv.Shutdown()
		t.Fatalf("embedded nats server did not become ready")
	}
	return srv, srv.ClientURL()
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func TestSmoke_NATSJetStreamOutboxDeliveryAndDLQ(t *testing.T) {
	dir := t.TempDir()
	natsSrv, natsURL := startEmbeddedNATS(t, filepath.Join(dir, "js"), -1)
	defer natsSrv.Shutdown()

	var okCalls, retryCalls, dlqCalls atomic.Int32
	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		text := string(raw)
		switch {
		case strings.Contains(text, "smoke-retry-event"):
			n := retryCalls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		case strings.Contains(text, "smoke-dlq-event"):
			dlqCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		default:
			okCalls.Add(1)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer feishuSrv.Close()

	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	spy := newSLIMetricsSpy()
	mqCfg := MQConfig{
		Enabled:    true,
		NatsURL:    natsURL,
		Stream:     "BILI_DYNAMIC",
		Subject:    "bili.dynamic.events",
		DLQSubject: "bili.dlq.dynamic",
		Durable:    "dynamic-feishu-deliverer",
		MaxDeliver: 3,
	}
	a := &app{
		Config: Config{
			Root:        dir,
			Mid:         322005137,
			DisplayName: "呆咪",
			Webhook:     feishuSrv.URL,
			MQ:          mqCfg,
		},
		Store:              st,
		Send:               feishu{Webhook: feishuSrv.URL},
		Metrics:            spy,
		Now:                time.Now,
		AsyncDelivery:      true,
		OutboxMaxAttempts:  3,
		OutboxBaseBackoff:  30 * time.Millisecond,
		OutboxMaxBackoff:   60 * time.Millisecond,
		OutboxSendTimeout:  2 * time.Second,
		OutboxPollInterval: 30 * time.Millisecond,
	}

	ctx, cancel := context.WithCancel(context.Background())
	bridge := newNATSMQBridge(a, mqCfg)
	a.mqBridge = bridge
	bridge.Start(ctx)
	defer func() {
		cancel()
		bridge.Close()
	}()

	go a.runOutboxWorker(ctx)

	waitCondition(t, 5*time.Second, "nats bridge connected", func() bool {
		return bridge.Connected()
	})

	now := time.Now()
	pOK := post{ID: "1001", Author: "呆咪", Text: "smoke-ok-event", PubTS: now.Unix(), Ready: true}
	pRetry := post{ID: "1002", Author: "呆咪", Text: "smoke-retry-event", PubTS: now.Unix(), Ready: true}
	pDLQ := post{ID: "1003", Author: "呆咪", Text: "smoke-dlq-event", PubTS: now.Unix(), Ready: true}
	for _, p := range []post{pOK, pRetry, pDLQ} {
		if err := st.Save(row{post: p, Hash: fingerprint(p)}); err != nil {
			t.Fatal(err)
		}
		if err := a.enqueue("new", p, post{}); err != nil {
			t.Fatal(err)
		}
	}

	waitCondition(t, 5*time.Second, "pOK and pRetry delivered and pDLQ dead-lettered", func() bool {
		delivered, _ := st.OutboxByStatus(outboxStatusDelivered)
		dead, _ := st.OutboxByStatus(outboxStatusDeadLetter)
		return len(delivered) == 2 && len(dead) == 1
	})

	// Publish duplicate of pOK with same EventKey -> JetStream Msg-Id dedup prevents re-delivery.
	if err := bridge.Publish(ctx, outboxEvent{
		EventKey: outboxEventKey("new", pOK),
		OpusID:   pOK.ID,
		Kind:     "new",
		Current:  pOK,
	}); err != nil {
		t.Fatalf("duplicate publish failed: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := okCalls.Load(); got != 1 {
		t.Fatalf("expected JetStream Msg-Id dedup to keep okCalls=1, got %d", got)
	}
	if retryCalls.Load() < 2 {
		t.Fatalf("expected retryCalls >= 2, got %d", retryCalls.Load())
	}
	if dlqCalls.Load() != 3 {
		t.Fatalf("expected dlqCalls == 3 (MaxDeliver), got %d", dlqCalls.Load())
	}

	// Verify DLQ subject received the dead-lettered envelope in JetStream.
	nc, err := nats.Connect(natsURL)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := nc.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	sub, err := js.PullSubscribe(mqCfg.DLQSubject, "test-dlq-inspector", nats.BindStream(mqCfg.Stream))
	if err != nil {
		t.Fatal(err)
	}
	dlqMsgs, err := sub.Fetch(1, nats.MaxWait(2*time.Second))
	if err != nil || len(dlqMsgs) != 1 {
		t.Fatalf("expected 1 message in DLQ subject %s, got %d err=%v", mqCfg.DLQSubject, len(dlqMsgs), err)
	}
	var dlqEnv mqDLQEnvelope
	if err := json.Unmarshal(dlqMsgs[0].Data, &dlqEnv); err != nil {
		t.Fatal(err)
	}
	if dlqEnv.OpusID != pDLQ.ID || dlqEnv.Attempts != 3 {
		t.Fatalf("unexpected DLQ envelope: %+v", dlqEnv)
	}

	spy.mu.Lock()
	defer spy.mu.Unlock()
	if !spy.mqConnected {
		t.Fatalf("expected mqConnected=true in metrics spy")
	}
	if spy.mqMessages["publish:ok"] < 3 || spy.mqMessages["consume:ok"] != 2 || spy.mqMessages["consume:retry"] < 1 || spy.mqMessages["consume:dlq"] != 1 {
		t.Fatalf("unexpected MQ metrics: %+v", spy.mqMessages)
	}
	if len(spy.outboxDur["new"]) != 2 {
		t.Fatalf("expected 2 NATS outbox delivery duration observations, got %v", spy.outboxDur["new"])
	}
}

func TestEdge_NATSOutageFallbackAndRecovery(t *testing.T) {
	dir := t.TempDir()
	port := freeTCPPort(t)
	storeDir := filepath.Join(dir, "js")
	natsSrv, natsURL := startEmbeddedNATS(t, storeDir, port)

	var deliveredCount atomic.Int32
	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		deliveredCount.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer feishuSrv.Close()

	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	mqCfg := MQConfig{
		Enabled:    true,
		NatsURL:    natsURL,
		Stream:     "BILI_DYNAMIC",
		Subject:    "bili.dynamic.events",
		DLQSubject: "bili.dlq.dynamic",
		Durable:    "dynamic-feishu-deliverer",
		MaxDeliver: 5,
	}
	a := &app{
		Config: Config{
			Root:        dir,
			Mid:         322005137,
			DisplayName: "呆咪",
			Webhook:     feishuSrv.URL,
			MQ:          mqCfg,
		},
		Store:              st,
		Send:               feishu{Webhook: feishuSrv.URL},
		Now:                time.Now,
		AsyncDelivery:      true,
		OutboxMaxAttempts:  5,
		OutboxBaseBackoff:  50 * time.Millisecond,
		OutboxMaxBackoff:   200 * time.Millisecond,
		OutboxSendTimeout:  2 * time.Second,
		OutboxPollInterval: 50 * time.Millisecond,
	}

	ctx, cancel := context.WithCancel(context.Background())
	bridge := newNATSMQBridge(a, mqCfg)
	a.mqBridge = bridge
	bridge.Start(ctx)
	defer func() {
		cancel()
		bridge.Close()
	}()
	go a.runOutboxWorker(ctx)

	waitCondition(t, 5*time.Second, "initial nats connect", func() bool {
		return bridge.Connected()
	})

	// Deliver event 1 while NATS is healthy.
	now := time.Now()
	p1 := post{ID: "2001", Author: "呆咪", Text: "before-outage", PubTS: now.Unix(), Ready: true}
	if err := st.Save(row{post: p1, Hash: fingerprint(p1)}); err != nil {
		t.Fatal(err)
	}
	if err := a.enqueue("new", p1, post{}); err != nil {
		t.Fatal(err)
	}
	waitCondition(t, 5*time.Second, "event 1 delivered", func() bool {
		return deliveredCount.Load() == 1
	})

	// Shut down NATS completely to simulate outage.
	natsSrv.Shutdown()
	waitCondition(t, 5*time.Second, "bridge detects disconnect", func() bool {
		return !bridge.Connected()
	})

	// Enqueue event 2 during NATS outage -> must stay safely pending in SQLite Outbox (0 loss, 0 DLQ).
	p2 := post{ID: "2002", Author: "呆咪", Text: "during-outage", PubTS: now.Unix(), Ready: true}
	if err := st.Save(row{post: p2, Hash: fingerprint(p2)}); err != nil {
		t.Fatal(err)
	}
	if err := a.enqueue("new", p2, post{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	pending, delivering, dead, err := st.OutboxCounts()
	if err != nil {
		t.Fatal(err)
	}
	if pending+delivering != 1 || dead != 0 || deliveredCount.Load() != 1 {
		t.Fatalf("expected event 2 buffered in SQLite outbox during outage: pending=%d delivering=%d dead=%d delivered=%d",
			pending, delivering, dead, deliveredCount.Load())
	}

	// Restart NATS on the same port and storeDir -> automatic reconnect, flush, and delivery!
	natsSrv2, _ := startEmbeddedNATS(t, storeDir, port)
	defer natsSrv2.Shutdown()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		delivered, _ := st.OutboxByStatus(outboxStatusDelivered)
		if bridge.Connected() && len(delivered) == 2 && deliveredCount.Load() == 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	p, d, dl, _ := st.OutboxCounts()
	deliv, _ := st.OutboxByStatus(outboxStatusDelivered)
	t.Fatalf("recovery state: connected=%v pending=%d delivering/queued=%d dead=%d delivered=%d feishuCalls=%d",
		bridge.Connected(), p, d, dl, len(deliv), deliveredCount.Load())
}
