package observability

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
)

// A nil *Telemetry must be a safe no-op for every recorder so callers that run
// without metrics (CLI commands, tests) never panic.
func TestNilTelemetryRecordersAreNoops(t *testing.T) {
	var nilT *Telemetry
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("nil telemetry panicked: %v", p)
		}
	}()
	nilT.ObservePublishToPush("new", "opus", time.Second)
	nilT.ObservePollDuration(time.Second)
	nilT.ObserveBiliAPI("feed_space", "ok", time.Second)
	nilT.IncBiliRiskEvent("feed_space", "412")
	nilT.SetBiliRiskBackoff(time.Second)
	nilT.SetAdaptiveInterval(time.Second)
	nilT.SetPolicyAdvisory("x", true)
	nilT.ObserveFeishu("webhook", "ok", time.Second)
	nilT.IncImageCache("miss")
	nilT.IncAuthFallback("ok")
	nilT.SetSessDataStatus(1)
	nilT.IncSessDataRefresh("ok")
	nilT.IncDelivery("new", "delivered")
	nilT.ObserveOutboxDeliveryDuration("new", time.Second)
	nilT.SetOutboxDepth("pending", 1)
	nilT.SetBlindSpotSeconds(1)
	nilT.IncPoll("anonymous", "ok")
	nilT.SetMQConnected(true)
	nilT.IncMQMessage("publish", "ok")
	nilT.Report(monitor.Status{})
}

// Negative durations/counts (clock skew, counter resets) must be clamped to 0
// instead of exporting negative gauges or poisoning histograms.
func TestNegativeObservationsAreClamped(t *testing.T) {
	tel := New()
	tel.ObservePollDuration(-time.Second)
	tel.ObserveBiliAPI("feed_space", "ok", -time.Second)
	tel.SetBiliRiskBackoff(-time.Second)
	tel.SetAdaptiveInterval(-time.Second)
	tel.ObserveFeishu("webhook", "error", -time.Second)
	tel.SetOutboxDepth("pending", -3)
	tel.SetBlindSpotSeconds(-9)
	tel.SetMQConnected(false)
	future := time.Now().Add(time.Hour)
	tel.Report(monitor.Status{LastListOK: future, MQConnected: false})
	tel.Report(monitor.Status{MQConnected: true})

	rec := httptest.NewRecorder()
	tel.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{`dynamic_monitor_outbox_depth{state="pending"} 0`, "dynamic_monitor_blind_spot_seconds 0"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in metrics:\n%s", want, body)
		}
	}
	if strings.Contains(body, "dynamic_monitor_blind_spot_seconds -") {
		t.Errorf("negative blind spot exported:\n%s", body)
	}
}

func TestApplyDefaultMemoryLimitRespectsEnv(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "256MiB")
	if got := ApplyDefaultMemoryLimit(); got <= 0 {
		t.Fatalf("expected previous limit when GOMEMLIMIT set, got %d", got)
	}
	t.Setenv("GOMEMLIMIT", "")
	if got := ApplyDefaultMemoryLimit(); got != defaultSoftMemoryLimit {
		t.Fatalf("default limit = %d, want %d", got, defaultSoftMemoryLimit)
	}
}
