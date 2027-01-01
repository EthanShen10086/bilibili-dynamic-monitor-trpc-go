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

func TestSmoke_RestartDoesNotReplayDeliveredJetStreamEvents(t *testing.T) {
	dir := t.TempDir()
	port := freeTCPPort(t)
	natsSrv, natsURL := startEmbeddedNATS(t, filepath.Join(dir, "js"), port)
	defer natsSrv.Shutdown()

	var feishuCalls atomic.Int32
	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		feishuCalls.Add(1)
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
	newTestApp := func() *app {
		return &app{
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
			OutboxBaseBackoff:  30 * time.Millisecond,
			OutboxMaxBackoff:   100 * time.Millisecond,
			OutboxSendTimeout:  2 * time.Second,
			OutboxPollInterval: 30 * time.Millisecond,
		}
	}

	// Run #1: deliver dynamic p1 through JetStream.
	a1 := newTestApp()
	ctx1, cancel1 := context.WithCancel(context.Background())
	b1 := newNATSMQBridge(a1, mqCfg)
	a1.mqBridge = b1
	b1.Start(ctx1)
	go a1.runOutboxWorker(ctx1)

	waitCondition(t, 5*time.Second, "bridge 1 connected", func() bool { return b1.Connected() })

	now := time.Now()
	p1 := post{ID: "3001", Author: "呆咪", Text: "restart-no-replay", PubTS: now.Unix(), Ready: true}
	if err := st.Save(row{post: p1, Hash: fingerprint(p1)}); err != nil {
		t.Fatal(err)
	}
	if err := a1.enqueue("new", p1, post{}); err != nil {
		t.Fatal(err)
	}
	waitCondition(t, 5*time.Second, "p1 delivered once", func() bool {
		ok, _ := st.IsOutboxDelivered(outboxEventKey("new", p1))
		return ok && feishuCalls.Load() == 1
	})

	// Verify durable consumer exists and record its Created timestamp.
	inspNC, err := nats.Connect(natsURL)
	if err != nil {
		t.Fatal(err)
	}
	defer inspNC.Close()
	inspJS, err := inspNC.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	waitCondition(t, 3*time.Second, "consumer ack_floor caught up", func() bool {
		ci, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
		return err == nil && ci.NumPending == 0 && ci.NumAckPending == 0
	})
	ciBefore, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
	if err != nil {
		t.Fatalf("ConsumerInfo before restart: %v", err)
	}

	// Exercise resetSub() as well: must NOT delete the durable consumer.
	b1.resetSub()
	ciAfterReset, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
	if err != nil {
		t.Fatalf("durable consumer deleted by resetSub: %v", err)
	}
	if !ciAfterReset.Created.Equal(ciBefore.Created) {
		t.Fatalf("durable consumer recreated after resetSub: before=%v after=%v", ciBefore.Created, ciAfterReset.Created)
	}

	// Shut down run #1 (simulating service restart).
	cancel1()
	b1.Close()

	// Durable consumer & ack_floor must survive Close().
	ciAfterClose, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
	if err != nil {
		t.Fatalf("durable consumer deleted by Close: %v", err)
	}
	if !ciAfterClose.Created.Equal(ciBefore.Created) {
		t.Fatalf("durable consumer Created changed after Close: before=%v after=%v", ciBefore.Created, ciAfterClose.Created)
	}
	if ciAfterClose.NumPending != 0 {
		t.Fatalf("expected NumPending=0 after Close, got %d", ciAfterClose.NumPending)
	}

	// Run #2: restart bridge against same JetStream + SQLite store.
	a2 := newTestApp()
	ctx2, cancel2 := context.WithCancel(context.Background())
	b2 := newNATSMQBridge(a2, mqCfg)
	a2.mqBridge = b2
	b2.Start(ctx2)
	defer func() {
		cancel2()
		b2.Close()
	}()
	go a2.runOutboxWorker(ctx2)

	waitCondition(t, 5*time.Second, "bridge 2 connected", func() bool { return b2.Connected() })
	time.Sleep(300 * time.Millisecond)
	if got := feishuCalls.Load(); got != 1 {
		t.Fatalf("expected zero replay after restart (feishuCalls=1), got %d", got)
	}

	// Defense-in-depth DB idempotency check: publish a brand-new NATS MsgId carrying
	// the already-delivered EventKey; consumer must ACK and skip without re-posting.
	dupPayload, err := json.Marshal(mqOutboxEnvelope{
		EventKey:  outboxEventKey("new", p1),
		OpusID:    p1.ID,
		Kind:      "new",
		Current:   p1,
		CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inspJS.Publish(mqCfg.Subject, dupPayload, nats.MsgId("forced-replay-"+p1.ID)); err != nil {
		t.Fatalf("publish forced replay: %v", err)
	}
	waitCondition(t, 3*time.Second, "forced replay consumed and acked", func() bool {
		ci, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
		return err == nil && ci.NumPending == 0 && ci.NumAckPending == 0
	})
	if got := feishuCalls.Load(); got != 1 {
		t.Fatalf("expected DB idempotency guard to suppress forced replay (feishuCalls=1), got %d", got)
	}
}

func TestSmoke_NewDynamicStillDeliversAfterRestart(t *testing.T) {
	dir := t.TempDir()
	port := freeTCPPort(t)
	natsSrv, natsURL := startEmbeddedNATS(t, filepath.Join(dir, "js"), port)
	defer natsSrv.Shutdown()

	var p1Calls, p2Calls atomic.Int32
	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		text := string(raw)
		switch {
		case strings.Contains(text, "before-restart-dyn"):
			p1Calls.Add(1)
		case strings.Contains(text, "after-restart-dyn"):
			p2Calls.Add(1)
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

	mqCfg := MQConfig{
		Enabled:    true,
		NatsURL:    natsURL,
		Stream:     "BILI_DYNAMIC",
		Subject:    "bili.dynamic.events",
		DLQSubject: "bili.dlq.dynamic",
		Durable:    "dynamic-feishu-deliverer",
		MaxDeliver: 5,
	}
	newTestApp := func() *app {
		return &app{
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
			OutboxBaseBackoff:  30 * time.Millisecond,
			OutboxMaxBackoff:   100 * time.Millisecond,
			OutboxSendTimeout:  2 * time.Second,
			OutboxPollInterval: 30 * time.Millisecond,
		}
	}

	now := time.Now()
	a1 := newTestApp()
	ctx1, cancel1 := context.WithCancel(context.Background())
	b1 := newNATSMQBridge(a1, mqCfg)
	a1.mqBridge = b1
	b1.Start(ctx1)
	go a1.runOutboxWorker(ctx1)

	waitCondition(t, 5*time.Second, "bridge 1 connected", func() bool { return b1.Connected() })

	p1 := post{ID: "3101", Author: "呆咪", Text: "before-restart-dyn", PubTS: now.Unix(), Ready: true}
	if err := st.Save(row{post: p1, Hash: fingerprint(p1)}); err != nil {
		t.Fatal(err)
	}
	if err := a1.enqueue("new", p1, post{}); err != nil {
		t.Fatal(err)
	}
	waitCondition(t, 5*time.Second, "p1 delivered", func() bool { return p1Calls.Load() == 1 })

	inspNC, err := nats.Connect(natsURL)
	if err != nil {
		t.Fatal(err)
	}
	defer inspNC.Close()
	inspJS, err := inspNC.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	waitCondition(t, 3*time.Second, "p1 acked in jetstream", func() bool {
		ci, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
		return err == nil && ci.NumPending == 0 && ci.NumAckPending == 0
	})
	ciBefore, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
	if err != nil {
		t.Fatal(err)
	}

	cancel1()
	b1.Close()

	// Restart bridge #2 and publish a genuinely new dynamic p2.
	a2 := newTestApp()
	ctx2, cancel2 := context.WithCancel(context.Background())
	b2 := newNATSMQBridge(a2, mqCfg)
	a2.mqBridge = b2
	b2.Start(ctx2)
	defer func() {
		cancel2()
		b2.Close()
	}()
	go a2.runOutboxWorker(ctx2)

	waitCondition(t, 5*time.Second, "bridge 2 connected", func() bool { return b2.Connected() })

	p2 := post{ID: "3102", Author: "呆咪", Text: "after-restart-dyn", PubTS: now.Add(time.Second).Unix(), Ready: true}
	if err := st.Save(row{post: p2, Hash: fingerprint(p2)}); err != nil {
		t.Fatal(err)
	}
	if err := a2.enqueue("new", p2, post{}); err != nil {
		t.Fatal(err)
	}
	waitCondition(t, 5*time.Second, "p2 delivered after restart", func() bool {
		ok, _ := st.IsOutboxDelivered(outboxEventKey("new", p2))
		return ok && p2Calls.Load() == 1
	})

	if p1Calls.Load() != 1 || p2Calls.Load() != 1 {
		t.Fatalf("expected p1=1 and p2=1, got p1=%d p2=%d", p1Calls.Load(), p2Calls.Load())
	}
	ciAfter, err := inspJS.ConsumerInfo(mqCfg.Stream, mqCfg.Durable)
	if err != nil {
		t.Fatal(err)
	}
	if !ciAfter.Created.Equal(ciBefore.Created) {
		t.Fatalf("durable consumer Created changed across restart: before=%v after=%v", ciBefore.Created, ciAfter.Created)
	}
}

func TestGuard_RefusesDefaultLiveNATSInTests(t *testing.T) {
	blocked := []string{
		"",
		"127.0.0.1:4222",
		"nats://127.0.0.1:4222",
		"nats://localhost:4222",
		"nats://[::1]:4222",
		"nats://127.0.0.1",
		"tls://localhost:4222",
	}
	for _, raw := range blocked {
		if !isDefaultLiveNATSURL(raw) {
			t.Errorf("expected isDefaultLiveNATSURL(%q) == true", raw)
		}
		if err := checkTestLiveNATSGuard(raw); err == nil {
			t.Errorf("expected checkTestLiveNATSGuard(%q) to fail during go test", raw)
		}
	}

	allowed := []string{
		"nats://127.0.0.1:14222",
		"nats://localhost:5222",
		"nats://nats.internal:4222",
		"nats://10.0.0.5:4222",
	}
	for _, raw := range allowed {
		if isDefaultLiveNATSURL(raw) {
			t.Errorf("expected isDefaultLiveNATSURL(%q) == false", raw)
		}
		if err := checkTestLiveNATSGuard(raw); err != nil {
			t.Errorf("expected checkTestLiveNATSGuard(%q) to allow, got: %v", raw, err)
		}
	}

	a := &app{Config: Config{Root: t.TempDir()}}
	b := newNATSMQBridge(a, MQConfig{Enabled: true, NatsURL: "nats://127.0.0.1:4222"})
	if _, err := b.ensureConnection(); err == nil || !strings.Contains(err.Error(), "refusing to connect") {
		t.Fatalf("expected ensureConnection to refuse default live NATS URL, got err=%v", err)
	}
}
