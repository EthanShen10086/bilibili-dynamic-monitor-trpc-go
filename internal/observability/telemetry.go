// Package observability provides bounded-cardinality Prometheus metrics.
package observability

import (
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
)

const defaultSoftMemoryLimit int64 = 512 << 20 // 512 MiB

var processStartTime = time.Now()

// ApplyDefaultMemoryLimit sets a 512 MiB Go soft memory limit when GOMEMLIMIT is unset.
func ApplyDefaultMemoryLimit() int64 {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) != "" {
		return debug.SetMemoryLimit(-1)
	}
	debug.SetMemoryLimit(defaultSoftMemoryLimit)
	return defaultSoftMemoryLimit
}

// Telemetry holds process and business metrics for /metrics.
type Telemetry struct {
	Registry *prometheus.Registry
	health   *prometheus.GaugeVec
	pending  prometheus.Gauge
	tracked  prometheus.Gauge
	lastPoll prometheus.Gauge
	lastOK   prometheus.Gauge

	publishToPush          *prometheus.HistogramVec
	pollDuration           prometheus.Histogram
	biliRequests           *prometheus.CounterVec
	biliDuration           *prometheus.HistogramVec
	biliRisk               *prometheus.CounterVec
	biliBackoff            prometheus.Gauge
	adaptiveInterval       prometheus.Gauge
	policyAdvisory         *prometheus.GaugeVec
	feishuReqs             *prometheus.CounterVec
	feishuDur              *prometheus.HistogramVec
	imageCache             *prometheus.CounterVec
	authFallback           *prometheus.CounterVec
	sessdataStatus         prometheus.Gauge
	sessdataRefresh        *prometheus.CounterVec
	deliveryTotal          *prometheus.CounterVec
	outboxDeliveryDuration *prometheus.HistogramVec
	outboxDepth            *prometheus.GaugeVec
	blindSpotSeconds       prometheus.Gauge
	pollTotal              *prometheus.CounterVec
	mqConnected            prometheus.Gauge
	mqMessages             *prometheus.CounterVec
	startTime              prometheus.Gauge

	mu sync.Mutex
}

var _ monitor.Metrics = (*Telemetry)(nil)

// New registers Go, process, business, risk-control, and performance metrics.
func New() *Telemetry {
	t := &Telemetry{Registry: prometheus.NewRegistry()}
	t.initStatusMetrics()
	t.initBusinessMetrics()
	t.initProcessMetrics()
	t.preinitSeries()
	return t
}

func (t *Telemetry) initStatusMetrics() {
	t.health = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dynamic_monitor_health",
		Help: "Current process, readiness and business health.",
	}, []string{"kind"})
	t.pending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_pending_jobs",
		Help: "Cards waiting to be sent.",
	})
	t.tracked = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_tracked_dynamics",
		Help: "Dynamics stored locally.",
	})
	t.lastPoll = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_last_poll_timestamp_seconds",
		Help: "Last poll timestamp.",
	})
	t.lastOK = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_last_list_ok_timestamp_seconds",
		Help: "Last successful list fetch timestamp.",
	})
	t.Registry.MustRegister(
		t.health,
		t.pending,
		t.tracked,
		t.lastPoll,
		t.lastOK,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
}

func (t *Telemetry) initBusinessMetrics() {
	t.publishToPush = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dynamic_monitor_publish_to_push_seconds",
		Help:    "End-to-end latency from Bilibili publish timestamp to Feishu delivery.",
		Buckets: []float64{1, 5, 10, 30, 60, 120, 300, 600, 1800, 3600},
	}, []string{"kind", "event"})
	t.pollDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "dynamic_monitor_poll_duration_seconds",
		Help:    "Duration of a full Poll() cycle in seconds.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60},
	})
	t.biliRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_bili_api_requests_total",
		Help: "Total Bilibili API requests by endpoint and outcome.",
	}, []string{"endpoint", "outcome"})
	t.biliDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dynamic_monitor_bili_api_duration_seconds",
		Help:    "Bilibili API request duration in seconds by endpoint.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 15},
	}, []string{"endpoint"})
	t.biliRisk = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_bili_risk_events_total",
		Help: "Bilibili risk-control and rate-limit events by endpoint and code.",
	}, []string{"endpoint", "code"})
	t.biliBackoff = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_bili_risk_backoff_seconds",
		Help: "Current Bilibili risk-control backoff wait duration in seconds.",
	})
	t.adaptiveInterval = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_adaptive_interval_seconds",
		Help: "Current self-adjusted base poll interval in seconds.",
	})
	t.policyAdvisory = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dynamic_monitor_policy_advisory",
		Help: "Policy advisory indicator (0=none, 1=advisory active).",
	}, []string{"reason"})
	t.feishuReqs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_feishu_requests_total",
		Help: "Total Feishu API/webhook requests by operation and outcome.",
	}, []string{"op", "outcome"})
	t.feishuDur = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dynamic_monitor_feishu_duration_seconds",
		Help:    "Feishu API/webhook request duration in seconds by operation.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20},
	}, []string{"op"})
	t.imageCache = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_image_cache_total",
		Help: "Feishu image cache lookup results (mem_hit, db_hit, miss).",
	}, []string{"result"})
	t.authFallback = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_auth_fallback_total",
		Help: "On-demand authenticated SESSDATA fallback outcomes.",
	}, []string{"result"})
	t.sessdataStatus = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_sessdata_status",
		Help: "Bilibili SESSDATA status (0=unconfigured, 1=valid, 2=refresh_recommended, -1=expired_or_invalid, -2=circuit_open).",
	})
	t.sessdataRefresh = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_sessdata_refresh_total",
		Help: "Automated Bilibili SESSDATA cookie refresh outcomes.",
	}, []string{"result"})
	t.deliveryTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_delivery_total",
		Help: "Total outbox delivery outcomes by event kind and status (delivered, retry, dead_letter, failed).",
	}, []string{"kind", "status"})
	t.outboxDeliveryDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dynamic_monitor_outbox_delivery_duration_seconds",
		Help:    "End-to-end delivery duration from outbox creation to final delivered ACK.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300},
	}, []string{"kind"})
	t.outboxDepth = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dynamic_monitor_outbox_depth",
		Help: "Current number of events in the SQLite WAL outbox by state (pending, dead_letter).",
	}, []string{"state"})
	t.blindSpotSeconds = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_blind_spot_seconds",
		Help: "Seconds elapsed since the last successful non-empty Bilibili feed poll.",
	})
	t.pollTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_poll_total",
		Help: "Total feed poll outcomes by source and outcome (ok, empty_feed, error, risk_control).",
	}, []string{"source", "outcome"})
	t.mqConnected = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_mq_connected",
		Help: "Whether NATS JetStream MQ is connected (1=connected, 0=disconnected).",
	})
	t.mqMessages = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dynamic_monitor_mq_messages_total",
		Help: "Total NATS JetStream MQ messages by direction (publish, consume) and status (ok, retry, dlq, error).",
	}, []string{"direction", "status"})
	t.Registry.MustRegister(
		t.publishToPush,
		t.pollDuration,
		t.biliRequests,
		t.biliDuration,
		t.biliRisk,
		t.biliBackoff,
		t.adaptiveInterval,
		t.policyAdvisory,
		t.feishuReqs,
		t.feishuDur,
		t.imageCache,
		t.authFallback,
		t.sessdataStatus,
		t.sessdataRefresh,
		t.deliveryTotal,
		t.outboxDeliveryDuration,
		t.outboxDepth,
		t.blindSpotSeconds,
		t.pollTotal,
		t.mqConnected,
		t.mqMessages,
	)
}

func (t *Telemetry) initProcessMetrics() {
	rss := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "dynamic_monitor_process_rss_bytes",
		Help: "Resident set size (RSS) of the monitor process in bytes.",
	}, processRSSBytes)
	t.startTime = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "dynamic_monitor_process_start_time_seconds",
		Help: "Start time of the monitor process since unix epoch in seconds.",
	})
	t.startTime.Set(float64(processStartTime.Unix()))

	revision := "unknown"
	if b, ok := debug.ReadBuildInfo(); ok {
		for _, s := range b.Settings {
			if s.Key == "vcs.revision" {
				revision = s.Value
			}
		}
	}
	info := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dynamic_monitor_build_info",
		Help: "Build revision.",
	}, []string{"revision"})
	info.WithLabelValues(revision).Set(1)
	t.Registry.MustRegister(rss, t.startTime, info)
}

func (t *Telemetry) preinitSeries() {
	t.publishToPush.WithLabelValues("opus", "new")
	t.biliRequests.WithLabelValues("feed_space", "ok")
	t.biliDuration.WithLabelValues("feed_space")
	t.biliRisk.WithLabelValues("feed_space", "412")
	t.biliRisk.WithLabelValues("feed_space", "-352")
	t.biliRisk.WithLabelValues("feed_space", "empty_feed")
	t.adaptiveInterval.Set(60)
	t.policyAdvisory.WithLabelValues("need_sessdata").Set(0)
	t.feishuReqs.WithLabelValues("webhook", "ok")
	t.feishuDur.WithLabelValues("webhook")
	for _, r := range []string{"mem_hit", "db_hit", "miss"} {
		t.imageCache.WithLabelValues(r)
	}
	for _, r := range []string{"ok", "empty_feed", "expired", "risk_blocked", "budget_skipped", "cooldown_skipped", "circuit_open"} {
		t.authFallback.WithLabelValues(r)
	}
	for _, r := range []string{"ok", "skipped_missing_creds", "failed", "circuit_open"} {
		t.sessdataRefresh.WithLabelValues(r)
	}
	t.sessdataStatus.Set(0)
	for _, kind := range []string{"new", "edit", "pin"} {
		t.outboxDeliveryDuration.WithLabelValues(kind)
		for _, st := range []string{"delivered", "retry", "dead_letter", "failed"} {
			t.deliveryTotal.WithLabelValues(kind, st)
		}
	}
	t.outboxDepth.WithLabelValues("pending").Set(0)
	t.outboxDepth.WithLabelValues("dead_letter").Set(0)
	t.blindSpotSeconds.Set(0)
	for _, src := range []string{"anonymous", "auth_fallback"} {
		for _, out := range []string{"ok", "empty_feed", "error", "risk_control"} {
			t.pollTotal.WithLabelValues(src, out)
		}
	}
	t.mqConnected.Set(0)
	for _, pair := range [][2]string{
		{"publish", "ok"},
		{"publish", "error"},
		{"consume", "ok"},
		{"consume", "retry"},
		{"consume", "dlq"},
		{"consume", "error"},
	} {
		t.mqMessages.WithLabelValues(pair[0], pair[1])
	}
}

// ObservePublishToPush records publish-to-Feishu delivery latency, clamping negative values to 0.
func (t *Telemetry) ObservePublishToPush(kind, event string, d time.Duration) {
	if t == nil {
		return
	}
	sec := d.Seconds()
	if sec < 0 {
		sec = 0
	}
	t.publishToPush.WithLabelValues(kind, event).Observe(sec)
}

// ObservePollDuration records a full Poll() cycle duration.
func (t *Telemetry) ObservePollDuration(d time.Duration) {
	if t == nil {
		return
	}
	sec := d.Seconds()
	if sec < 0 {
		sec = 0
	}
	t.pollDuration.Observe(sec)
}

// ObserveBiliAPI records a Bilibili API call count and duration.
func (t *Telemetry) ObserveBiliAPI(endpoint, outcome string, d time.Duration) {
	if t == nil {
		return
	}
	t.biliRequests.WithLabelValues(endpoint, outcome).Inc()
	sec := d.Seconds()
	if sec < 0 {
		sec = 0
	}
	t.biliDuration.WithLabelValues(endpoint).Observe(sec)
}

// IncBiliRiskEvent records a Bilibili risk-control or rate-limit event.
func (t *Telemetry) IncBiliRiskEvent(endpoint, code string) {
	if t == nil {
		return
	}
	t.biliRisk.WithLabelValues(endpoint, code).Inc()
}

// SetBiliRiskBackoff sets the current Bilibili risk-control backoff wait in seconds.
func (t *Telemetry) SetBiliRiskBackoff(d time.Duration) {
	if t == nil {
		return
	}
	sec := d.Seconds()
	if sec < 0 {
		sec = 0
	}
	t.biliBackoff.Set(sec)
}

// SetAdaptiveInterval sets the current self-adjusted base poll interval in seconds.
func (t *Telemetry) SetAdaptiveInterval(d time.Duration) {
	if t == nil {
		return
	}
	sec := d.Seconds()
	if sec < 0 {
		sec = 0
	}
	t.adaptiveInterval.Set(sec)
}

// SetPolicyAdvisory sets a policy advisory gauge (0 or 1) for the given reason.
func (t *Telemetry) SetPolicyAdvisory(reason string, active bool) {
	if t == nil {
		return
	}
	val := 0.0
	if active {
		val = 1
	}
	t.policyAdvisory.WithLabelValues(reason).Set(val)
}

// ObserveFeishu records a Feishu request count and duration.
func (t *Telemetry) ObserveFeishu(op, outcome string, d time.Duration) {
	if t == nil {
		return
	}
	t.feishuReqs.WithLabelValues(op, outcome).Inc()
	sec := d.Seconds()
	if sec < 0 {
		sec = 0
	}
	t.feishuDur.WithLabelValues(op).Observe(sec)
}

// IncImageCache records an image cache lookup outcome (mem_hit, db_hit, miss).
func (t *Telemetry) IncImageCache(result string) {
	if t == nil {
		return
	}
	t.imageCache.WithLabelValues(result).Inc()
}

// IncAuthFallback records an on-demand authenticated fallback outcome.
func (t *Telemetry) IncAuthFallback(result string) {
	if t == nil {
		return
	}
	t.authFallback.WithLabelValues(result).Inc()
}

// SetSessDataStatus updates the SESSDATA session health status gauge.
func (t *Telemetry) SetSessDataStatus(status int) {
	if t == nil {
		return
	}
	t.sessdataStatus.Set(float64(status))
}

// IncSessDataRefresh records an automated SESSDATA cookie refresh outcome.
func (t *Telemetry) IncSessDataRefresh(result string) {
	if t == nil {
		return
	}
	t.sessdataRefresh.WithLabelValues(result).Inc()
}

// IncDelivery records an outbox delivery outcome (delivered, retry, dead_letter, failed).
func (t *Telemetry) IncDelivery(kind, status string) {
	if t == nil {
		return
	}
	t.deliveryTotal.WithLabelValues(kind, status).Inc()
}

// ObserveOutboxDeliveryDuration records end-to-end delivery duration from outbox creation to delivered ACK.
func (t *Telemetry) ObserveOutboxDeliveryDuration(kind string, d time.Duration) {
	if t == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	t.outboxDeliveryDuration.WithLabelValues(kind).Observe(d.Seconds())
}

// SetOutboxDepth sets the current outbox queue depth for a state (pending, dead_letter).
func (t *Telemetry) SetOutboxDepth(state string, count int) {
	if t == nil {
		return
	}
	if count < 0 {
		count = 0
	}
	t.outboxDepth.WithLabelValues(state).Set(float64(count))
}

// SetBlindSpotSeconds sets seconds elapsed since the last successful non-empty feed poll.
func (t *Telemetry) SetBlindSpotSeconds(seconds float64) {
	if t == nil {
		return
	}
	if seconds < 0 {
		seconds = 0
	}
	t.blindSpotSeconds.Set(seconds)
}

// IncPoll records a feed poll outcome by source and outcome.
func (t *Telemetry) IncPoll(source, outcome string) {
	if t == nil {
		return
	}
	t.pollTotal.WithLabelValues(source, outcome).Inc()
}

// SetMQConnected updates the NATS JetStream connection gauge.
func (t *Telemetry) SetMQConnected(connected bool) {
	if t == nil {
		return
	}
	if connected {
		t.mqConnected.Set(1)
		return
	}
	t.mqConnected.Set(0)
}

// IncMQMessage records a NATS JetStream publish or consume outcome.
func (t *Telemetry) IncMQMessage(direction, status string) {
	if t == nil {
		return
	}
	t.mqMessages.WithLabelValues(direction, status).Inc()
}

// Report updates gauges from a status snapshot. Secret-bearing fields are ignored.
func (t *Telemetry) Report(s monitor.Status) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for k, v := range map[string]bool{"live": s.Live(now), "ready": s.Ready(now), "business": s.Health(now) == nil} {
		value := 0.0
		if v {
			value = 1
		}
		t.health.WithLabelValues(k).Set(value)
	}
	t.pending.Set(float64(s.Pending))
	t.outboxDepth.WithLabelValues("pending").Set(float64(s.Pending))
	t.outboxDepth.WithLabelValues("dead_letter").Set(float64(s.DeadLetter))
	if s.MQConnected {
		t.mqConnected.Set(1)
	} else {
		t.mqConnected.Set(0)
	}
	t.tracked.Set(float64(s.Tracked))
	if !s.LastPoll.IsZero() {
		t.lastPoll.Set(float64(s.LastPoll.Unix()))
	}
	if !s.LastListOK.IsZero() {
		t.lastOK.Set(float64(s.LastListOK.Unix()))
		gap := now.Sub(s.LastListOK).Seconds()
		if gap < 0 {
			gap = 0
		}
		t.blindSpotSeconds.Set(gap)
	} else {
		t.blindSpotSeconds.Set(0)
	}
}

// Handler serves the Prometheus registry.
func (t *Telemetry) Handler() http.Handler {
	return promhttp.HandlerFor(t.Registry, promhttp.HandlerOpts{Timeout: 2 * time.Second})
}
