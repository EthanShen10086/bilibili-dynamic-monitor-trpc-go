package trpchost

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
	"gopkg.in/yaml.v3"
	trpc "trpc.group/trpc-go/trpc-go"
	thttp "trpc.group/trpc-go/trpc-go/http"
)

const ServiceName = "trpc.dynamic.monitor.Status"

func Run(ctx context.Context, root string) error {
	lock, err := monitor.AcquireInstanceLock(filepath.Join(root, "var"))
	if err != nil {
		return err
	}
	defer lock.Close()
	app, err := monitor.Open(root)
	if err != nil {
		return err
	}
	defer app.Close()
	defer app.MarkStopped()
	cfg, err := load(root)
	if err != nil {
		return err
	}
	closePlugins, err := trpc.SetupPlugins(cfg.Plugins)
	if err != nil {
		return fmt.Errorf("初始化 tRPC 插件: %w", err)
	}
	defer closePlugins()
	if err := trpc.SetupClients(&cfg.Client); err != nil {
		return fmt.Errorf("初始化 tRPC 客户端: %w", err)
	}
	server := trpc.NewServerWithConfig(cfg)
	thttp.RegisterNoProtocolServiceMux(server.Service(ServiceName), handler(app))
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	server.RegisterOnShutdown(cancel)
	errCh := make(chan error, 2)
	go func() { errCh <- app.Loop(worker) }()
	go func() { errCh <- server.Serve() }()
	go monitor.WatchLogs(worker, root)
	var runErr error
	select {
	case runErr = <-errCh:
	case <-ctx.Done():
	}
	cancel()
	done := make(chan struct{})
	go func() {
		_ = server.Close(nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		return fmt.Errorf("tRPC 停止超时")
	}
	return runErr
}

func handler(app *monitor.Runner) http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, code int, body string) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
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
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/livez", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			write(w, http.StatusMethodNotAllowed, "")
			return
		}
		if !app.Snapshot().Live(time.Now()) {
			write(w, http.StatusServiceUnavailable, "down\n")
			return
		}
		write(w, http.StatusOK, "ok\n")
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			write(w, http.StatusMethodNotAllowed, "")
			return
		}
		if err := app.Snapshot().Health(time.Now()); err != nil {
			write(w, http.StatusServiceUnavailable, "unhealthy\n")
			return
		}
		write(w, http.StatusOK, "ok\n")
	})
	return mux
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
