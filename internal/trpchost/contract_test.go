package trpchost

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/observability"
)

func TestContract_HTTPStatusHealthAndMetricsEndpoints(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner, err := monitor.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()

	now := time.Now()
	runner.ReplaceStatus(monitor.Status{
		UpdatedAt:        now,
		LastPoll:         now,
		LastListOK:       now.Add(-45 * time.Second),
		Interval:         60,
		Running:          true,
		Tracked:          12,
		Pending:          1,
		DeadLetter:       2,
		BlindSpotSeconds: 45,
	})
	tel := observability.New()
	tel.Report(runner.Snapshot())
	tel.IncDelivery("new", "delivered")
	tel.ObserveOutboxDeliveryDuration("new", 150*time.Millisecond)
	tel.IncPoll("anonymous", "ok")

	handler := HandlerWithMetrics(runner, tel.Handler(), "contract-secret-token")

	// Health probes are open without auth.
	for _, ep := range []string{"/healthz", "/livez", "/readyz"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ep, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", ep, rec.Code)
		}
		// Non-GET rejected with 405.
		recPost := httptest.NewRecorder()
		handler.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, ep, nil))
		if recPost.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s = %d, want 405", ep, recPost.Code)
		}
	}

	// /status and /metrics enforce Bearer auth when token configured.
	for _, ep := range []string{"/status", "/metrics"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ep, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", ep, rec.Code)
		}
	}

	// Authenticated /status contract check.
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	req.Header.Set("Authorization", "Bearer contract-secret-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("invalid /status JSON: %v", err)
	}
	for _, field := range []string{"tracked", "pending", "dead_letter", "blind_spot_seconds", "running"} {
		if _, ok := st[field]; !ok {
			t.Fatalf("/status JSON missing contract field %q: %v", field, st)
		}
	}

	// Authenticated /metrics contract check.
	mreq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	mreq.Header.Set("Authorization", "Bearer contract-secret-token")
	mrec := httptest.NewRecorder()
	handler.ServeHTTP(mrec, mreq)
	if mrec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want 200", mrec.Code)
	}
	body := mrec.Body.String()
	for _, metric := range []string{
		"dynamic_monitor_delivery_total",
		"dynamic_monitor_outbox_delivery_duration_seconds",
		"dynamic_monitor_outbox_depth",
		"dynamic_monitor_blind_spot_seconds",
		"dynamic_monitor_poll_total",
	} {
		if !strings.Contains(body, metric) {
			t.Fatalf("/metrics missing SLI metric %q", metric)
		}
	}
	_ = filepath.Clean(dir)
}
