package observability

import (
	"net/http"
	"net/http/httptest"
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
	response := httptest.NewRecorder()
	telemetry.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := response.Body.String()
	for _, expected := range []string{`dynamic_monitor_health{kind="live"} 1`, `dynamic_monitor_pending_jobs 2`, `dynamic_monitor_tracked_dynamics 4`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("missing %s in %s", expected, body)
		}
	}
	if strings.Contains(body, "metrics-secret") {
		t.Fatal("metrics expose secret")
	}
}
