package trpchost

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	trpc "trpc.group/trpc-go/trpc-go"
	thttp "trpc.group/trpc-go/trpc-go/http"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/observability"
)

const ServiceName = "trpc.dynamic.monitor.Status"

// Handler serves loopback status, probes and optional metrics without token auth.
func Handler(app *monitor.Runner) http.Handler {
	return HandlerWithMetrics(app, nil, "")
}

// HandlerWithMetrics serves /status, /livez, /readyz, /healthz and optional /metrics.
// token is optional: empty keeps local defaults open; a non-empty value requires
// constant-time Bearer auth on /status and /metrics. Health probes stay open.
func HandlerWithMetrics(app *monitor.Runner, metrics http.Handler, token string) http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, code int, body string) {
		w.WriteHeader(code)
		if _, err := w.Write([]byte(body)); err != nil {
			return
		}
	}
	protect := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !authorize(r, token) {
				write(w, http.StatusUnauthorized, "unauthorized\n")
				return
			}
			next(w, r)
		}
	}
	if metrics != nil {
		mux.HandleFunc("/metrics", protect(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				write(w, http.StatusMethodNotAllowed, "")
				return
			}
			metrics.ServeHTTP(w, r)
		}))
	}
	mux.HandleFunc("/status", protect(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			write(w, http.StatusMethodNotAllowed, "")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		b, err := json.Marshal(app.Snapshot())
		if err != nil {
			write(w, http.StatusInternalServerError, "")
			return
		}
		if _, err := w.Write(b); err != nil {
			return
		}
	}))
	probe := func(check func(monitor.Status, time.Time) bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				write(w, http.StatusMethodNotAllowed, "")
				return
			}
			if !check(app.Snapshot(), time.Now()) {
				write(w, http.StatusServiceUnavailable, "down\n")
				return
			}
			write(w, http.StatusOK, "ok\n")
		}
	}
	mux.HandleFunc("/admin/dlq", protect(handleAdminDLQ(app, write)))
	mux.HandleFunc("/admin/dlq/replay", protect(handleAdminDLQReplay(app, write)))
	mux.HandleFunc("/livez", probe(func(s monitor.Status, now time.Time) bool { return s.Live(now) }))
	mux.HandleFunc("/readyz", probe(func(s monitor.Status, now time.Time) bool { return s.Ready(now) }))
	mux.HandleFunc("/healthz", probe(func(s monitor.Status, now time.Time) bool { return s.Health(now) == nil }))
	return mux
}

func handleAdminDLQ(app *monitor.Runner, write func(http.ResponseWriter, int, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			write(w, http.StatusMethodNotAllowed, "")
			return
		}
		limit := 0
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				write(w, http.StatusBadRequest, "invalid limit\n")
				return
			}
			limit = n
		}
		items, err := app.ListDLQ(limit)
		if err != nil {
			write(w, http.StatusInternalServerError, monitor.RedactSecrets(err.Error())+"\n")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"count": len(items), "items": items})
	}
}

func handleAdminDLQReplay(app *monitor.Runner, write func(http.ResponseWriter, int, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			write(w, http.StatusMethodNotAllowed, "")
			return
		}
		var req struct {
			Key string `json:"key"`
			All bool   `json:"all"`
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			write(w, http.StatusBadRequest, "invalid body\n")
			return
		}
		if len(strings.TrimSpace(string(body))) == 0 || json.Unmarshal(body, &req) != nil {
			write(w, http.StatusBadRequest, "invalid json\n")
			return
		}
		if !req.All && strings.TrimSpace(req.Key) == "" {
			write(w, http.StatusBadRequest, "key or all is required\n")
			return
		}
		if req.All && strings.TrimSpace(req.Key) != "" {
			write(w, http.StatusBadRequest, "key and all are mutually exclusive\n")
			return
		}
		replayed, err := app.ReplayDLQ(req.Key, req.All)
		if err != nil {
			write(w, http.StatusInternalServerError, monitor.RedactSecrets(err.Error())+"\n")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"replayed": replayed})
	}
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if _, err := w.Write(b); err != nil {
		return
	}
}

func authorize(r *http.Request, token string) bool {
	if token == "" {
		return true
	}
	got := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(got, prefix) {
		subtle.ConstantTimeCompare([]byte(token), []byte(token))
		return false
	}
	provided := []byte(strings.TrimPrefix(got, prefix))
	want := []byte(token)
	if len(provided) != len(want) {
		subtle.ConstantTimeCompare(want, want)
		return false
	}
	return subtle.ConstantTimeCompare(provided, want) == 1
}

// Run starts the tRPC status server and the polling worker, then shuts down
// both when ctx is cancelled or either side exits.
func Run(ctx context.Context, root string) error {
	lock, err := monitor.AcquireInstanceLock(filepath.Join(root, "var"))
	if err != nil {
		return err
	}
	defer func() {
		if err := lock.Close(); err != nil {
			return
		}
	}()
	app, err := monitor.Open(root)
	if err != nil {
		return err
	}
	defer func() {
		if err := app.Close(); err != nil {
			return
		}
	}()
	defer app.MarkStopped()
	cfg, err := load(root)
	if err != nil {
		return err
	}
	closePlugins, err := trpc.SetupPlugins(cfg.Plugins)
	if err != nil {
		return fmt.Errorf("初始化 tRPC 插件: %w", err)
	}
	defer func() {
		if err := closePlugins(); err != nil {
			return
		}
	}()
	if err := trpc.SetupClients(&cfg.Client); err != nil {
		return fmt.Errorf("初始化 tRPC 客户端: %w", err)
	}
	observability.ApplyDefaultMemoryLimit()
	telemetry := observability.New()
	app.SetMetrics(telemetry)
	server := trpc.NewServerWithConfig(cfg)
	token := strings.TrimSpace(os.Getenv("MONITOR_STATUS_TOKEN"))
	thttp.RegisterNoProtocolServiceMux(server.Service(ServiceName), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		telemetry.Report(app.Snapshot())
		HandlerWithMetrics(app, telemetry.Handler(), token).ServeHTTP(w, r)
	}))
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	server.RegisterOnShutdown(cancel)
	errCh := make(chan error, 2)
	go func() {
		defer monitor.RecoverAndLog("poll_loop")
		errCh <- app.Loop(worker)
	}()
	go func() { errCh <- server.Serve() }()
	go func() {
		defer monitor.RecoverAndLog("watch_logs")
		monitor.WatchLogs(worker, root)
	}()
	var runErr error
	workerFinished := false
	select {
	case runErr = <-errCh:
		workerFinished = true
	case <-ctx.Done():
	}
	cancel()
	if !workerFinished {
		select {
		case err := <-errCh:
			if runErr == nil {
				runErr = err
			}
		case <-time.After(8 * time.Second):
		}
	}
	done := make(chan struct{})
	go func() {
		if err := server.Close(nil); err != nil {
			return
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		return fmt.Errorf("tRPC 停止超时")
	}
	return runErr
}

func load(root string) (*trpc.Config, error) {
	b, err := os.ReadFile(filepath.Join(root, "trpc_go.yaml"))
	if err != nil {
		return nil, err
	}
	var cfg trpc.Config
	if yaml.Unmarshal(b, &cfg) != nil {
		return nil, fmt.Errorf("trpc_go.yaml 无法解析")
	}
	if len(cfg.Server.Service) != 1 || cfg.Server.Service[0].Name != ServiceName || cfg.Server.Service[0].Protocol != "http" {
		return nil, fmt.Errorf("trpc_go.yaml 需要一个名为 %s 的 HTTP 服务", ServiceName)
	}
	svc := cfg.Server.Service[0]
	if svc.Address != "" || svc.Nic != "" || cfg.Server.Admin.Nic != "" {
		return nil, fmt.Errorf("请使用明确的回环 IP，不要用 address/NIC 覆盖")
	}
	for _, ip := range []string{svc.IP, cfg.Server.Admin.IP} {
		parsed := net.ParseIP(ip)
		if parsed == nil || !parsed.IsLoopback() {
			return nil, fmt.Errorf("状态接口只监听本机回环地址，容器里的健康检查也走 127.0.0.1")
		}
	}
	if svc.Port == 0 || cfg.Server.Admin.Port == 0 || svc.Port == cfg.Server.Admin.Port {
		return nil, fmt.Errorf("状态端口和管理端口需要是两个不同端口")
	}
	return &cfg, nil
}
