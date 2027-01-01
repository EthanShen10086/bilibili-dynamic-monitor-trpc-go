package observability

import (
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
)

func TestMetricsExcludeSecretsAndReportHealth(t *testing.T) {
	telemetry := New()
	now := time.Now()
	telemetry.Report(monitor.Status{
		UpdatedAt:  now,
		LastPoll:   now,
		LastListOK: now,
		Interval:   60,
		Running:    true,
		Pending:    2,
		Tracked:    4,
		LastError:  "Cookie: SESSDATA=metrics-secret",
	})
	telemetry.ObservePublishToPush("opus", "new", -5*time.Second)
	telemetry.ObservePublishToPush("video", "edit", 12*time.Second)
	telemetry.ObservePollDuration(250 * time.Millisecond)
	telemetry.ObserveBiliAPI("feed_space", "ok", 100*time.Millisecond)
	telemetry.IncBiliRiskEvent("feed_space", "412")
	telemetry.IncBiliRiskEvent("feed_space", "empty_feed")
	telemetry.SetBiliRiskBackoff(120 * time.Second)
	telemetry.SetAdaptiveInterval(90 * time.Second)
	telemetry.SetPolicyAdvisory("need_sessdata", true)
	telemetry.ObserveFeishu("webhook", "ok", 80*time.Millisecond)
	telemetry.IncImageCache("mem_hit")
	telemetry.IncImageCache("db_hit")
	telemetry.IncImageCache("miss")
	telemetry.IncAuthFallback("ok")
	telemetry.IncAuthFallback("cooldown_skipped")
	telemetry.SetSessDataStatus(1)
	telemetry.IncSessDataRefresh("ok")
	telemetry.IncSessDataRefresh("skipped_missing_creds")
	telemetry.IncDelivery("new", "delivered")
	telemetry.ObserveOutboxDeliveryDuration("new", 250*time.Millisecond)
	telemetry.ObserveOutboxDeliveryDuration("pin", -1*time.Second)
	telemetry.IncDelivery("new", "retry")
	telemetry.IncDelivery("new", "dead_letter")
	telemetry.SetOutboxDepth("pending", 2)
	telemetry.SetOutboxDepth("dead_letter", 1)
	telemetry.SetBlindSpotSeconds(125)
	telemetry.IncPoll("anonymous", "ok")
	telemetry.IncPoll("anonymous", "empty_feed")
	telemetry.SetMQConnected(true)
	telemetry.IncMQMessage("publish", "ok")
	telemetry.IncMQMessage("consume", "ok")

	response := httptest.NewRecorder()
	telemetry.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := response.Body.String()
	for _, expected := range []string{
		`dynamic_monitor_health{kind="live"} 1`,
		`dynamic_monitor_pending_jobs 2`,
		`dynamic_monitor_tracked_dynamics 4`,
		`dynamic_monitor_publish_to_push_seconds_count{event="new",kind="opus"} 1`,
		`dynamic_monitor_publish_to_push_seconds_count{event="edit",kind="video"} 1`,
		`dynamic_monitor_poll_duration_seconds_count 1`,
		`dynamic_monitor_bili_api_requests_total{endpoint="feed_space",outcome="ok"} 1`,
		`dynamic_monitor_bili_api_duration_seconds_count{endpoint="feed_space"} 1`,
		`dynamic_monitor_bili_risk_events_total{code="412",endpoint="feed_space"} 1`,
		`dynamic_monitor_bili_risk_events_total{code="empty_feed",endpoint="feed_space"} 1`,
		`dynamic_monitor_bili_risk_backoff_seconds 120`,
		`dynamic_monitor_adaptive_interval_seconds 90`,
		`dynamic_monitor_policy_advisory{reason="need_sessdata"} 1`,
		`dynamic_monitor_feishu_requests_total{op="webhook",outcome="ok"} 1`,
		`dynamic_monitor_feishu_duration_seconds_count{op="webhook"} 1`,
		`dynamic_monitor_image_cache_total{result="mem_hit"} 1`,
		`dynamic_monitor_image_cache_total{result="db_hit"} 1`,
		`dynamic_monitor_image_cache_total{result="miss"} 1`,
		`dynamic_monitor_auth_fallback_total{result="ok"} 1`,
		`dynamic_monitor_auth_fallback_total{result="cooldown_skipped"} 1`,
		`dynamic_monitor_sessdata_status 1`,
		`dynamic_monitor_sessdata_refresh_total{result="ok"} 1`,
		`dynamic_monitor_sessdata_refresh_total{result="skipped_missing_creds"} 1`,
		`dynamic_monitor_delivery_total{kind="new",status="delivered"} 1`,
		`dynamic_monitor_outbox_delivery_duration_seconds_count{kind="new"} 1`,
		`dynamic_monitor_outbox_delivery_duration_seconds_bucket{kind="new",le="0.25"} 1`,
		`dynamic_monitor_outbox_delivery_duration_seconds_count{kind="pin"} 1`,
		`dynamic_monitor_delivery_total{kind="new",status="retry"} 1`,
		`dynamic_monitor_delivery_total{kind="new",status="dead_letter"} 1`,
		`dynamic_monitor_outbox_depth{state="pending"} 2`,
		`dynamic_monitor_outbox_depth{state="dead_letter"} 1`,
		`dynamic_monitor_blind_spot_seconds 125`,
		`dynamic_monitor_poll_total{outcome="ok",source="anonymous"} 1`,
		`dynamic_monitor_poll_total{outcome="empty_feed",source="anonymous"} 1`,
		`dynamic_monitor_mq_connected 1`,
		`dynamic_monitor_mq_messages_total{direction="publish",status="ok"} 1`,
		`dynamic_monitor_mq_messages_total{direction="consume",status="ok"} 1`,
		`dynamic_monitor_process_rss_bytes`,
		`dynamic_monitor_process_start_time_seconds`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("missing %s in metrics output", expected)
		}
	}
	if strings.Contains(body, "metrics-secret") {
		t.Fatal("metrics expose secret")
	}
}

func TestApplyDefaultMemoryLimit(t *testing.T) {
	prev := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })
	t.Setenv("GOMEMLIMIT", "")
	got := ApplyDefaultMemoryLimit()
	if got != defaultSoftMemoryLimit {
		t.Fatalf("expected %d, got %d", defaultSoftMemoryLimit, got)
	}
}
