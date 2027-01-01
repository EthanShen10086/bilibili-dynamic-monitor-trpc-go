package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/monitor"
	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/observability"
	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/trpchost"
)

func main() {
	observability.ApplyDefaultMemoryLimit()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	root := "."
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "--root" {
		root = args[1]
		args = args[2:]
	}
	if len(args) == 0 {
		args = []string{"run"}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := dispatch(ctx, root, args); err != nil {
		slog.Error("command_failed", "error", monitor.RedactSecrets(err.Error()))
		os.Exit(1)
	}
}

func dispatch(ctx context.Context, root string, args []string) error {
	switch args[0] {
	case "run":
		return trpchost.Run(ctx, root)
	case "check-config":
		probe := len(args) > 1 && args[1] == "--probe"
		return monitor.CheckConfig(ctx, root, probe)
	case "test-notification":
		return monitor.TestNotification(ctx, root)
	case "catchup":
		limit, force, err := monitor.ParseCatchup(args[1:])
		if err != nil {
			return err
		}
		return monitor.Catchup(ctx, root, limit, force)
	case "status":
		text, err := monitor.ReadStatusText(root)
		if err != nil {
			return err
		}
		fmt.Println(text)
		return nil
	case "dlq":
		return monitor.RunDLQ(root, args[1:], os.Stdout)
	case "service":
		if len(args) < 2 {
			return fmt.Errorf("用法: service install|start|stop|health")
		}
		return monitor.Service(root, args[1])
	default:
		return fmt.Errorf("未知命令 %s", args[0])
	}
}
