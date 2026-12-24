// Package observability provides bounded-cardinality Prometheus metrics.
package observability

import (
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
)

// Telemetry holds process metrics for /metrics.
type Telemetry struct {
	Registry *prometheus.Registry
	health   *prometheus.GaugeVec
	pending  prometheus.Gauge
	tracked  prometheus.Gauge
	lastPoll prometheus.Gauge
	lastOK   prometheus.Gauge
	mu       sync.Mutex
}

// New registers Go, process and monitor gauges.
func New() *Telemetry {
	t := &Telemetry{Registry: prometheus.NewRegistry()}
	t.health = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "dynamic_monitor_health", Help: "Current process, readiness and business health."}, []string{"kind"})
	t.pending = prometheus.NewGauge(prometheus.GaugeOpts{Name: "dynamic_monitor_pending_jobs", Help: "Cards waiting to be sent."})
	t.tracked = prometheus.NewGauge(prometheus.GaugeOpts{Name: "dynamic_monitor_tracked_dynamics", Help: "Dynamics stored locally."})
	t.lastPoll = prometheus.NewGauge(prometheus.GaugeOpts{Name: "dynamic_monitor_last_poll_timestamp_seconds", Help: "Last poll timestamp."})
	t.lastOK = prometheus.NewGauge(prometheus.GaugeOpts{Name: "dynamic_monitor_last_list_ok_timestamp_seconds", Help: "Last successful list fetch timestamp."})
	t.Registry.MustRegister(t.health, t.pending, t.tracked, t.lastPoll, t.lastOK, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	revision := "unknown"
	if b, ok := debug.ReadBuildInfo(); ok {
		for _, s := range b.Settings {
			if s.Key == "vcs.revision" {
				revision = s.Value
			}
		}
	}
	info := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "dynamic_monitor_build_info", Help: "Build revision."}, []string{"revision"})
	info.WithLabelValues(revision).Set(1)
	t.Registry.MustRegister(info)
	return t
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
	t.tracked.Set(float64(s.Tracked))
	if !s.LastPoll.IsZero() {
		t.lastPoll.Set(float64(s.LastPoll.Unix()))
	}
	if !s.LastListOK.IsZero() {
		t.lastOK.Set(float64(s.LastListOK.Unix()))
	}
}

// Handler serves the Prometheus registry.
func (t *Telemetry) Handler() http.Handler {
	return promhttp.HandlerFor(t.Registry, promhttp.HandlerOpts{Timeout: 2 * time.Second})
}
