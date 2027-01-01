package trpchost

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
)

func TestAdminDLQ_EndpointsAndAuth(t *testing.T) {
	now := time.Now()
	app := writeStatusApp(t, monitor.Status{
		UpdatedAt:  now,
		LastPoll:   now,
		LastListOK: now,
		Interval:   60,
		Running:    true,
	})
	h := HandlerWithMetrics(app, nil, "admin-tok")

	// Unauthorized requests
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/admin/dlq"},
		{http.MethodPost, "/admin/dlq/replay"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	authed := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer admin-tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// GET /admin/dlq empty
	rec := authed(http.MethodGet, "/admin/dlq", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/dlq = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Count int               `json:"count"`
		Items []monitor.DLQItem `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Count != 0 || len(listResp.Items) != 0 {
		t.Fatalf("expected 0 items, got %+v", listResp)
	}

	// GET /admin/dlq with valid and invalid limit + 405
	if r := authed(http.MethodGet, "/admin/dlq?limit=10", ""); r.Code != http.StatusOK {
		t.Fatalf("limit=10 = %d", r.Code)
	}
	if r := authed(http.MethodGet, "/admin/dlq?limit=abc", ""); r.Code != http.StatusBadRequest {
		t.Fatalf("limit=abc = %d, want 400", r.Code)
	}
	if r := authed(http.MethodPost, "/admin/dlq", ""); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /admin/dlq = %d, want 405", r.Code)
	}

	// POST /admin/dlq/replay validation + happy path
	if r := authed(http.MethodGet, "/admin/dlq/replay", ""); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /admin/dlq/replay = %d, want 405", r.Code)
	}
	for _, badBody := range []string{"", "{bad", `{}`, `{"key":"k","all":true}`} {
		if r := authed(http.MethodPost, "/admin/dlq/replay", badBody); r.Code != http.StatusBadRequest {
			t.Fatalf("bad body %q = %d, want 400", badBody, r.Code)
		}
	}
	r := authed(http.MethodPost, "/admin/dlq/replay", `{"all":true}`)
	if r.Code != http.StatusOK {
		t.Fatalf("replay all = %d: %s", r.Code, r.Body.String())
	}
	var replayResp struct {
		Replayed int64 `json:"replayed"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &replayResp); err != nil || replayResp.Replayed != 0 {
		t.Fatalf("unexpected replayResp: %+v err=%v", replayResp, err)
	}
}

func TestHostHandlerWrapperAndLoadErrors(t *testing.T) {
	now := time.Now()
	app := writeStatusApp(t, monitor.Status{
		UpdatedAt: now, LastPoll: now, LastListOK: now, Interval: 60, Running: true,
	})
	rec := httptest.NewRecorder()
	Handler(app).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("Handler /healthz = %d", rec.Code)
	}

	// load() error branches
	missing := t.TempDir()
	if _, err := load(missing); err == nil {
		t.Fatal("expected missing trpc_go.yaml error")
	}

	cases := []struct {
		name string
		yaml string
	}{
		{"bad_yaml", ":::bad"},
		{"wrong_service", "server:\n  service:\n    - name: other\n      protocol: http\n      ip: 127.0.0.1\n      port: 19039\n"},
		{"nic_override", "server:\n  admin:\n    ip: 127.0.0.1\n    port: 19040\n  service:\n    - name: " + ServiceName + "\n      protocol: http\n      ip: 127.0.0.1\n      nic: eth0\n      port: 19039\n"},
		{"non_loopback", "server:\n  admin:\n    ip: 127.0.0.1\n    port: 19040\n  service:\n    - name: " + ServiceName + "\n      protocol: http\n      ip: 0.0.0.0\n      port: 19039\n"},
		{"same_port", "server:\n  admin:\n    ip: 127.0.0.1\n    port: 19039\n  service:\n    - name: " + ServiceName + "\n      protocol: http\n      ip: 127.0.0.1\n      port: 19039\n"},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "trpc_go.yaml"), []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := load(dir); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestRun_ValidationAndLockErrors(t *testing.T) {
	// Missing config.yaml
	if err := Run(context.Background(), t.TempDir()); err == nil {
		t.Fatal("expected error when config.yaml missing")
	}
	// Missing trpc_go.yaml
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), dir); err == nil {
		t.Fatal("expected error when trpc_go.yaml missing")
	}
	// Instance lock held
	lock, err := monitor.AcquireInstanceLock(filepath.Join(dir, "var"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := Run(context.Background(), dir); err == nil {
		t.Fatal("expected instance lock error")
	}
}
