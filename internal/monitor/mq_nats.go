package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

const (
	defaultMQConnectTimeout  = 5 * time.Second
	defaultMQPublishTimeout  = 5 * time.Second
	defaultMQFetchWait       = 300 * time.Millisecond
	defaultMQReconnectDelay  = 500 * time.Millisecond
	defaultMQAckWait         = 30 * time.Second
	defaultMQStreamDupWindow = 2 * time.Minute
	defaultMQStreamMaxAge    = 7 * 24 * time.Hour
)

type mqOutboxEnvelope struct {
	EventKey  string    `json:"event_key"`
	OpusID    string    `json:"opus_id"`
	Kind      string    `json:"kind"`
	Current   post      `json:"current"`
	Previous  post      `json:"previous"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

type mqDLQEnvelope struct {
	mqOutboxEnvelope
	Attempts int       `json:"attempts"`
	Error    string    `json:"error"`
	FailedAt time.Time `json:"failed_at"`
}

type natsMQBridge struct {
	app *app
	cfg MQConfig

	mu        sync.RWMutex
	nc        *nats.Conn
	js        nats.JetStreamContext
	sub       *nats.Subscription
	connected atomic.Bool

	wg     sync.WaitGroup
	cancel context.CancelFunc
}

func newNATSMQBridge(a *app, cfg MQConfig) *natsMQBridge {
	return &natsMQBridge{
		app: a,
		cfg: cfg,
	}
}

func (b *natsMQBridge) Connected() bool {
	return b != nil && b.connected.Load()
}

func (b *natsMQBridge) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	b.cancel = cancel
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer RecoverAndLog("nats_mq_bridge")
		b.run(ctx)
	}()
}

func isDefaultLiveNATSURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if !strings.Contains(s, "://") {
		s = "nats://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		port = "4222"
	}
	if port != "4222" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func checkTestLiveNATSGuard(raw string) error {
	if testing.Testing() && isDefaultLiveNATSURL(raw) {
		return fmt.Errorf("refusing to connect to default live NATS URL %q during go test; use an ephemeral embedded test server port", raw)
	}
	return nil
}

func (b *natsMQBridge) Close() {
	if b.cancel != nil {
		b.cancel()
	}
	b.wg.Wait()
	b.mu.Lock()
	nc := b.nc
	b.sub = nil
	b.js = nil
	b.nc = nil
	b.mu.Unlock()
	// Do NOT call sub.Unsubscribe() on a JetStream durable consumer: in nats.go,
	// Unsubscribe deletes the durable consumer and its ack_floor on the server,
	// causing the next startup to recreate the consumer with DeliverAll and replay
	// historical messages. Flushing pending ACKs and closing nc after the fetch
	// loop stops preserves the durable consumer and its ack_floor across restarts.
	if nc != nil {
		if err := nc.FlushTimeout(2 * time.Second); err != nil && !errors.Is(err, nats.ErrConnectionClosed) {
			Event(b.app.Config.Root, "mq_flush_failed", map[string]any{"reason": safeLogReason(err)})
		}
		nc.Close()
	}
	b.setConnected(false)
}

func (b *natsMQBridge) setConnected(v bool) {
	b.connected.Store(v)
	b.app.setMQConnected(v)
}

func (b *natsMQBridge) run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := b.ensureReady(ctx); err != nil {
			b.setConnected(false)
			if !sleepCtx(ctx, defaultMQReconnectDelay) {
				return
			}
			continue
		}
		b.setConnected(true)
		b.app.signalOutbox()
		b.consumeUntilError(ctx)
	}
}

func (b *natsMQBridge) ensureReady(ctx context.Context) error {
	js, err := b.ensureConnection()
	if err != nil {
		return err
	}
	if err := b.ensureStream(ctx, js); err != nil {
		return err
	}
	return b.ensureSubscription(js)
}

func (b *natsMQBridge) ensureConnection() (nats.JetStreamContext, error) {
	b.mu.RLock()
	nc, js := b.nc, b.js
	b.mu.RUnlock()
	if nc != nil && js != nil && !nc.IsClosed() {
		if !nc.IsConnected() {
			return nil, nats.ErrDisconnected
		}
		return js, nil
	}

	if err := checkTestLiveNATSGuard(b.cfg.NatsURL); err != nil {
		return nil, err
	}
	opts := buildNATSOptions(b.cfg, b.setConnected, b.app.signalOutbox)
	conn, err := nats.Connect(b.cfg.NatsURL, opts...)
	if err != nil {
		return nil, err
	}
	jsCtx, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return nil, err
	}
	b.mu.Lock()
	old := b.nc
	b.nc = conn
	b.js = jsCtx
	b.sub = nil
	b.mu.Unlock()
	if old != nil && !old.IsClosed() {
		old.Close()
	}
	return jsCtx, nil
}

func (b *natsMQBridge) ensureStream(ctx context.Context, js nats.JetStreamContext) error {
	streamCtx, cancel := context.WithTimeout(ctx, defaultMQPublishTimeout)
	defer cancel()
	if _, err := js.StreamInfo(b.cfg.Stream, nats.Context(streamCtx)); err == nil {
		return nil
	}
	_, err := js.AddStream(&nats.StreamConfig{
		Name:       b.cfg.Stream,
		Subjects:   []string{b.cfg.Subject, b.cfg.DLQSubject},
		Storage:    nats.FileStorage,
		Duplicates: defaultMQStreamDupWindow,
		MaxAge:     defaultMQStreamMaxAge,
	}, nats.Context(streamCtx))
	if err != nil && !errors.Is(err, nats.ErrStreamNameAlreadyInUse) {
		return err
	}
	return nil
}

func (b *natsMQBridge) ensureSubscription(js nats.JetStreamContext) error {
	b.mu.RLock()
	existing := b.sub
	b.mu.RUnlock()
	if existing != nil && existing.IsValid() {
		return nil
	}
	maxDeliver := b.cfg.MaxDeliver
	if maxDeliver <= 0 {
		maxDeliver = defaultOutboxMaxAttempts
	}
	if _, err := js.ConsumerInfo(b.cfg.Stream, b.cfg.Durable); err != nil {
		_, addErr := js.AddConsumer(b.cfg.Stream, &nats.ConsumerConfig{
			Durable:       b.cfg.Durable,
			FilterSubject: b.cfg.Subject,
			AckPolicy:     nats.AckExplicitPolicy,
			MaxDeliver:    maxDeliver,
			AckWait:       defaultMQAckWait,
		})
		if addErr != nil && !errors.Is(addErr, nats.ErrConsumerNameAlreadyInUse) {
			return addErr
		}
	}
	sub, err := js.PullSubscribe(
		b.cfg.Subject,
		b.cfg.Durable,
		nats.Bind(b.cfg.Stream, b.cfg.Durable),
	)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.sub = sub
	b.mu.Unlock()
	return nil
}

func (b *natsMQBridge) consumeUntilError(ctx context.Context) {
	for ctx.Err() == nil {
		b.mu.RLock()
		sub := b.sub
		nc := b.nc
		b.mu.RUnlock()
		if sub == nil || nc == nil || !nc.IsConnected() {
			b.resetSub()
			return
		}
		msgs, err := sub.Fetch(1, nats.MaxWait(defaultMQFetchWait))
		if err != nil {
			if errors.Is(err, nats.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
				continue
			}
			b.resetSub()
			return
		}
		for _, msg := range msgs {
			b.handleMessage(ctx, msg)
		}
	}
}

func (b *natsMQBridge) resetSub() {
	// Drop only the local subscription handle so ensureSubscription re-binds to the
	// existing durable consumer without deleting it or resetting its ack_floor.
	b.mu.Lock()
	b.sub = nil
	b.mu.Unlock()
}

func (b *natsMQBridge) Publish(ctx context.Context, ev outboxEvent) error {
	b.mu.RLock()
	nc, js := b.nc, b.js
	b.mu.RUnlock()
	if nc == nil || js == nil || !nc.IsConnected() {
		b.app.incMQMessage("publish", "error")
		return nats.ErrDisconnected
	}
	payload, err := json.Marshal(mqOutboxEnvelope{
		EventKey:  ev.EventKey,
		OpusID:    ev.OpusID,
		Kind:      ev.Kind,
		Current:   ev.Current,
		Previous:  ev.Previous,
		CreatedAt: ev.CreatedAt,
	})
	if err != nil {
		b.app.incMQMessage("publish", "error")
		return err
	}
	pubCtx, cancel := context.WithTimeout(ctx, defaultMQPublishTimeout)
	defer cancel()
	_, err = js.Publish(b.cfg.Subject, payload, nats.MsgId(ev.EventKey), nats.Context(pubCtx))
	if err != nil {
		b.app.incMQMessage("publish", "error")
		return err
	}
	b.app.incMQMessage("publish", "ok")
	return nil
}

func (b *natsMQBridge) publishDLQ(ctx context.Context, ev outboxEvent, attempts int, sendErr error) error {
	b.mu.RLock()
	nc, js := b.nc, b.js
	b.mu.RUnlock()
	if nc == nil || js == nil || !nc.IsConnected() {
		return nats.ErrDisconnected
	}
	payload, err := json.Marshal(mqDLQEnvelope{
		mqOutboxEnvelope: mqOutboxEnvelope{
			EventKey:  ev.EventKey,
			OpusID:    ev.OpusID,
			Kind:      ev.Kind,
			Current:   ev.Current,
			Previous:  ev.Previous,
			CreatedAt: ev.CreatedAt,
		},
		Attempts: attempts,
		Error:    safeLogReason(sendErr),
		FailedAt: b.app.now().UTC(),
	})
	if err != nil {
		return err
	}
	pubCtx, cancel := context.WithTimeout(ctx, defaultMQPublishTimeout)
	defer cancel()
	_, err = js.Publish(b.cfg.DLQSubject, payload, nats.MsgId(ev.EventKey+":dlq"), nats.Context(pubCtx))
	return err
}

func (b *natsMQBridge) handleMessage(ctx context.Context, msg *nats.Msg) {
	var env mqOutboxEnvelope
	if err := json.Unmarshal(msg.Data, &env); err != nil {
		logClose(msg.Term())
		b.app.incMQMessage("consume", "error")
		return
	}
	ev := outboxEvent{
		EventKey:  env.EventKey,
		OpusID:    env.OpusID,
		Kind:      env.Kind,
		Current:   env.Current,
		Previous:  env.Previous,
		CreatedAt: env.CreatedAt,
	}
	if b.app.Store != nil {
		delivered, err := b.app.Store.IsOutboxDelivered(ev.EventKey)
		if err != nil {
			logClose(msg.NakWithDelay(b.app.outboxBaseBackoff()))
			b.app.incMQMessage("consume", "retry")
			return
		}
		if delivered {
			Event(b.app.Config.Root, "mq_duplicate_skipped", map[string]any{
				"event_key": ev.EventKey,
				"opus_id":   ev.OpusID,
				"kind":      ev.Kind,
			})
			if err := msg.Ack(); err != nil {
				b.app.incMQMessage("consume", "error")
				return
			}
			b.app.incMQMessage("consume", "dedup")
			return
		}
	}
	if err := b.app.sendOutboxCard(ctx, ev); err != nil {
		b.handleDeliveryError(ctx, msg, ev, err)
		return
	}
	if err := b.app.completeOutboxDelivery(ev); err != nil {
		logClose(msg.NakWithDelay(b.app.outboxBaseBackoff()))
		b.app.incMQMessage("consume", "retry")
		return
	}
	if err := msg.Ack(); err != nil {
		b.app.incMQMessage("consume", "error")
		return
	}
	b.app.incMQMessage("consume", "ok")
}

func (b *natsMQBridge) handleDeliveryError(ctx context.Context, msg *nats.Msg, ev outboxEvent, sendErr error) {
	attempts := mqDeliveredCount(msg)
	maxDeliver := b.cfg.MaxDeliver
	if maxDeliver <= 0 {
		maxDeliver = defaultOutboxMaxAttempts
	}
	if attempts >= maxDeliver {
		if dlqErr := b.publishDLQ(ctx, ev, attempts, sendErr); dlqErr != nil {
			Event(b.app.Config.Root, "mq_dlq_publish_failed", map[string]any{"opus_id": ev.OpusID, "reason": safeLogReason(dlqErr)})
		}
		if markErr := b.app.Store.MarkOutboxDeadLetter(ev.EventKey, attempts, sendErr.Error(), b.app.now()); markErr != nil {
			Event(b.app.Config.Root, "outbox_dlq_mark_failed", map[string]any{"opus_id": ev.OpusID, "reason": safeLogReason(markErr)})
		}
		logClose(msg.Term())
		b.app.recordMQDeadLetter(ev, attempts, sendErr)
		return
	}
	delay := outboxRetryDelay(attempts, b.app.outboxBaseBackoff(), b.app.outboxMaxBackoff())
	logClose(msg.NakWithDelay(delay))
	b.app.recordMQRetry(ev, attempts, delay, sendErr)
}

func mqDeliveredCount(msg *nats.Msg) int {
	meta, err := msg.Metadata()
	if err != nil || meta == nil || meta.NumDelivered == 0 {
		return 1
	}
	return int(meta.NumDelivered)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (a *app) setMQConnected(connected bool) {
	a.mu.Lock()
	a.state.MQConnected = connected
	a.mu.Unlock()
	if a.Metrics != nil {
		a.Metrics.SetMQConnected(connected)
	}
}

func (a *app) incMQMessage(direction, status string) {
	if a.Metrics != nil {
		a.Metrics.IncMQMessage(direction, status)
	}
}

func (a *app) publishOutboxToMQ(ctx context.Context, ev outboxEvent) error {
	if err := a.mqBridge.Publish(ctx, ev); err != nil {
		delay := a.outboxBaseBackoff()
		if delay > 2*time.Second {
			delay = 2 * time.Second
		}
		if reqErr := a.Store.RequeueOutboxPending(ev.EventKey, err.Error(), a.now(), delay); reqErr != nil {
			return fmt.Errorf("mq publish failed (%w) and requeue failed: %w", err, reqErr)
		}
		a.refreshOutboxMetrics()
		return err
	}
	if err := a.Store.MarkOutboxQueuedMQ(ev.EventKey, a.now()); err != nil {
		return err
	}
	a.refreshOutboxMetrics()
	return nil
}

func (a *app) recordMQRetry(ev outboxEvent, attempts int, delay time.Duration, sendErr error) {
	if a.Metrics != nil {
		a.Metrics.IncDelivery(ev.Kind, "failed")
		a.Metrics.IncDelivery(ev.Kind, "retry")
		a.Metrics.IncMQMessage("consume", "retry")
	}
	Event(a.Config.Root, "send_failed", map[string]any{
		"opus_id":     ev.Current.ID,
		"kind":        ev.Kind,
		"attempts":    attempts,
		"dead":        false,
		"via":         "nats_jetstream",
		"retry_after": delay.String(),
		"reason":      safeLogReason(sendErr),
	})
}

func (a *app) recordMQDeadLetter(ev outboxEvent, attempts int, sendErr error) {
	if a.Metrics != nil {
		a.Metrics.IncDelivery(ev.Kind, "failed")
		a.Metrics.IncDelivery(ev.Kind, "dead_letter")
		a.Metrics.IncMQMessage("consume", "dlq")
	}
	Event(a.Config.Root, "send_failed", map[string]any{
		"opus_id":  ev.Current.ID,
		"kind":     ev.Kind,
		"attempts": attempts,
		"dead":     true,
		"via":      "nats_jetstream",
		"reason":   safeLogReason(sendErr),
	})
	a.refreshOutboxMetrics()
}

func buildNATSOptions(cfg MQConfig, onConnected func(bool), onReconnect func()) []nats.Option {
	opts := []nats.Option{
		nats.Name("bilibili-dynamic-monitor"),
		nats.Timeout(defaultMQConnectTimeout),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(defaultMQReconnectDelay),
		nats.DisconnectErrHandler(func(_ *nats.Conn, _ error) {
			if onConnected != nil {
				onConnected(false)
			}
		}),
		nats.ReconnectHandler(func(_ *nats.Conn) {
			if onConnected != nil {
				onConnected(true)
			}
			if onReconnect != nil {
				onReconnect()
			}
		}),
		nats.ClosedHandler(func(_ *nats.Conn) {
			if onConnected != nil {
				onConnected(false)
			}
		}),
	}
	if token := strings.TrimSpace(cfg.Token); token != "" {
		opts = append(opts, nats.Token(token))
	}
	if caFile := strings.TrimSpace(cfg.TLSCAFile); caFile != "" {
		opts = append(opts, nats.RootCAs(caFile))
	}
	return opts
}
