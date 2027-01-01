package trpchost

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
)

type failingWriter struct {
	header http.Header
	code   int
}

func (f *failingWriter) Header() http.Header {
	if f.header == nil {
		f.header = http.Header{}
	}
	return f.header
}
func (f *failingWriter) Write([]byte) (int, error) { return 0, errors.New("client disconnected") }
func (f *failingWriter) WriteHeader(code int)      { f.code = code }

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("body read failed") }
func (failingBody) Close() error             { return nil }

// Clients that disconnect mid-response must not panic the status server.
func TestHandlersTolerateClientDisconnect(t *testing.T) {
	now := time.Now()
	app := writeStatusApp(t, monitor.Status{UpdatedAt: now, LastPoll: now, LastListOK: now, Interval: 60, Running: true})
	h := HandlerWithMetrics(app, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), "")
	for _, path := range []string{"/status", "/healthz", "/livez", "/admin/dlq"} {
		w := &failingWriter{}
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	}
	w := &failingWriter{}
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/status", nil))
	if w.code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /status code = %d", w.code)
	}
	w = &failingWriter{}
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/dlq/replay", strings.NewReader(`{"all":true}`)))
	if w.code != http.StatusOK {
		t.Fatalf("replay code = %d", w.code)
	}
}

func TestAdminDLQReplayRejectsUnreadableBody(t *testing.T) {
	app := writeStatusApp(t, monitor.Status{UpdatedAt: time.Now(), Interval: 60})
	h := HandlerWithMetrics(app, nil, "")
	req := httptest.NewRequest(http.MethodPost, "/admin/dlq/replay", nil)
	req.Body = failingBody{}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid body") {
		t.Fatalf("unreadable body = %d %q", rec.Code, rec.Body.String())
	}
}

// When the SQLite store is unavailable the admin DLQ endpoints must answer 500
// with a redacted error instead of pretending the DLQ is empty.
func TestAdminDLQReportsStoreFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("bilibili:\n  mid: 1\n  interval_seconds: 60\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app, err := monitor.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	h := HandlerWithMetrics(app, nil, "")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/dlq", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET /admin/dlq on closed store = %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/dlq/replay", strings.NewReader(`{"all":true}`)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("POST replay on closed store = %d %q", rec.Code, rec.Body.String())
	}
}

func TestAuthorizeRejectsMalformedBearer(t *testing.T) {
	app := writeStatusApp(t, monitor.Status{UpdatedAt: time.Now(), Interval: 60})
	h := HandlerWithMetrics(app, nil, "status-secret")
	for _, auth := range []string{"Basic status-secret", "Bearer short", "Bearer status-secretx"} {
		req := httptest.NewRequest(http.MethodGet, "/status", nil)
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("auth %q = %d, want 401", auth, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	req.Header.Set("Authorization", "Bearer status-secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("correct token = %d", rec.Code)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// deadProxy accepts connections and closes them immediately so any outbound
// HTTPS request fails locally without touching Bilibili, Feishu or NATS.
func deadProxy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}

func isolateOutbound(t *testing.T) {
	t.Helper()
	proxy := deadProxy(t)
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(k, proxy)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("FEISHU_WEBHOOK", "")
	t.Setenv("NATS_URL", "")
	t.Setenv("BILIBILI_SESSDATA", "")
	t.Setenv("BILIBILI_COOKIE", "")
}

func writeRunRoot(t *testing.T, trpcYAML string) (string, int) {
	root, port, _ := writeRunRootAdmin(t, trpcYAML)
	return root, port
}

func writeRunRootAdmin(t *testing.T, trpcYAML string) (string, int, int) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\nmq:\n  enabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	admin := freePort(t)
	body := strings.ReplaceAll(strings.ReplaceAll(trpcYAML, "PORT", fmt.Sprint(port)), "ADMIN", fmt.Sprint(admin))
	if err := os.WriteFile(filepath.Join(root, "trpc_go.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, port, admin
}

func TestRunRejectsInvalidTRPCConfig(t *testing.T) {
	isolateOutbound(t)
	root, _ := writeRunRoot(t, "server:\n  service: []\n")
	if err := Run(context.Background(), root); err == nil {
		t.Fatal("expected trpc config validation error")
	}
}
