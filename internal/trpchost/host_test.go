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

	"trpc.group/trpc-go/trpc-go/errs"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
)

func writeStatusApp(t *testing.T, st monitor.Status) *monitor.Runner {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("bilibili:\n  mid: 1\n  interval_seconds: 60\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app, err := monitor.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	app.ReplaceStatus(st)
	return app
}

func TestFrameworkConfigLoopback(t *testing.T) {
	c, err := load("../..")
	if err != nil || c.Server.Service[0].IP != "127.0.0.1" || c.Server.Admin.IP != "127.0.0.1" {
		t.Fatal(c, err)
	}
}

func TestIndependentProbesAndMetrics(t *testing.T) {
	now := time.Now()
	app := writeStatusApp(t, monitor.Status{
		UpdatedAt:  now,
		LastPoll:   now,
		LastListOK: now,
		Interval:   60,
		Running:    true,
		Webhook:    true,
	})
	h := HandlerWithMetrics(app, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("dynamic_monitor_up 1\n"))
	}), "")
	for path, code := range map[string]int{"/livez": 200, "/readyz": 200, "/healthz": 200, "/metrics": 200, "/status": 200} {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != code {
			t.Fatalf("%s: %d", path, r.Code)
		}
		r = httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodPost, path, nil))
		if r.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s: %d", path, r.Code)
		}
	}
}

func TestReadyzFailsWhenNotRunning(t *testing.T) {
	now := time.Now()
	app := writeStatusApp(t, monitor.Status{
		UpdatedAt:  now,
		LastPoll:   now,
		LastListOK: now,
		Interval:   60,
		Running:    false,
	})
	h := HandlerWithMetrics(app, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), "")
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if r.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz = %d", r.Code)
	}
	r = httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if r.Code != http.StatusOK {
		t.Fatalf("livez should still pass on a fresh heartbeat: %d", r.Code)
	}
}

func TestHTTPStatusRedactsSecrets(t *testing.T) {
	now := time.Now()
	app := writeStatusApp(t, monitor.Status{
		UpdatedAt:  now,
		LastPoll:   now,
		LastListOK: now,
		Interval:   60,
		Running:    true,
		LastError:  "GET failed Cookie: SESSDATA=http_sess_aaa webhook https://open.feishu.cn/open-apis/bot/v2/hook/http-hook-ccc Authorization: Bearer http_bearer_eee",
	})
	h := HandlerWithMetrics(app, nil, "")
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/status", nil))
	if r.Code != 200 {
		t.Fatalf("/status = %d", r.Code)
	}
	if ct := r.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type %q", ct)
	}
	body := r.Body.String()
	for _, leak := range []string{"http_sess_aaa", "http-hook-ccc", "http_bearer_eee"} {
		if strings.Contains(body, leak) {
			t.Errorf("/status leaked %q: %s", leak, body)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["running"] != true {
		t.Fatalf("running field: %v", decoded["running"])
	}
}

func TestOptionalStatusTokenAuth(t *testing.T) {
	now := time.Now()
	app := writeStatusApp(t, monitor.Status{
		UpdatedAt:  now,
		LastPoll:   now,
		LastListOK: now,
		Interval:   60,
		Running:    true,
		Webhook:    true,
	})
	open := HandlerWithMetrics(app, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), "")
	r := httptest.NewRecorder()
	open.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/status", nil))
	if r.Code != 200 {
		t.Fatalf("empty token should keep local default open: %d", r.Code)
	}

	secured := HandlerWithMetrics(app, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), "status-secret")
	r = httptest.NewRecorder()
	secured.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/status", nil))
	if r.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: %d", r.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	req.Header.Set("Authorization", "Bearer wrong-secret")
	r = httptest.NewRecorder()
	secured.ServeHTTP(r, req)
	if r.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", r.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer status-secret")
	r = httptest.NewRecorder()
	secured.ServeHTTP(r, req)
	if r.Code != 200 {
		t.Fatalf("metrics with token: %d", r.Code)
	}
	r = httptest.NewRecorder()
	secured.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if r.Code != 200 {
		t.Fatalf("health probes stay open for docker: %d", r.Code)
	}
}

func TestRecoveryReturnsErrorAfterPanic(t *testing.T) {
	rsp, err := recovery(context.Background(), nil, func(context.Context, interface{}) (interface{}, error) {
		panic("sensitive")
	})
	if err == nil || rsp != nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatal(rsp, err)
	}
	if errs.Code(err) != errs.RetServerSystemErr {
		t.Fatalf("code %d", errs.Code(err))
	}
}
