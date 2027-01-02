package monitor

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigExample_ValidAndIsolated(t *testing.T) {
	examplePath := filepath.Join("..", "..", "config.example.yaml")
	raw, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatalf("read config.example.yaml: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_WEBHOOK", "")
	t.Setenv("NATS_AUTH_TOKEN", "")
	t.Setenv("NATS_TLS_CA_FILE", "")
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig(config.example.yaml): %v", err)
	}
	if cfg.Mid <= 0 || cfg.MQ.Stream != "BILI_DYNAMIC" || cfg.MQ.DLQSubject != "bili.dlq.dynamic" {
		t.Fatalf("unexpected parsed example config: %+v", cfg)
	}
}

func TestDLQ_ListAndReplay_StoreRunnerAndCLI(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runner.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	p1 := post{ID: "dlq-101", Kind: "opus", Text: "first"}
	p2 := post{ID: "dlq-102", Kind: "opus", Text: "second"}
	if err := runner.Store.EnqueueOutbox("new", p1, post{}, now, 1); err != nil {
		t.Fatal(err)
	}
	if err := runner.Store.EnqueueOutbox("new", p2, post{}, now.Add(time.Second), 1); err != nil {
		t.Fatal(err)
	}
	secretErr := "failed Cookie: SESSDATA=secret_dlq_val hook " + "https://open.feishu.cn/open-apis/bot/v2/" + "hook/dlq-secret-hook"
	if dead, _, _, err := runner.Store.MarkOutboxRetryOrDead("dlq-101:new", secretErr, now, time.Second, time.Minute); err != nil || !dead {
		t.Fatalf("expected dead_letter for dlq-101: dead=%v err=%v", dead, err)
	}
	if dead, _, _, err := runner.Store.MarkOutboxRetryOrDead("dlq-102:new", "timeout 503", now.Add(2*time.Second), time.Second, time.Minute); err != nil || !dead {
		t.Fatalf("expected dead_letter for dlq-102: dead=%v err=%v", dead, err)
	}

	items, err := runner.ListDLQ(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	for _, it := range items {
		if strings.Contains(it.LastError, "secret_dlq_val") || strings.Contains(it.LastError, "dlq-secret-hook") {
			t.Fatalf("DLQ item leaked secret: %q", it.LastError)
		}
	}

	// Limit normalization
	if limited, err := runner.ListDLQ(1); err != nil || len(limited) != 1 {
		t.Fatalf("limit=1 got %d err=%v", len(limited), err)
	}
	if normalizeDLQLimit(0) != defaultDLQListLimit || normalizeDLQLimit(99999) != maxDLQListLimit {
		t.Fatalf("normalizeDLQLimit unexpected")
	}

	// Validation errors
	if _, err := runner.ReplayDLQ("", false); err == nil {
		t.Fatal("expected error when neither key nor all set")
	}
	if _, err := runner.ReplayDLQ("dlq-101:new", true); err == nil {
		t.Fatal("expected error when both key and all set")
	}

	// Replay single key via Runner
	n, err := runner.ReplayDLQ("dlq-101:new", false)
	if err != nil || n != 1 {
		t.Fatalf("ReplayDLQ single: n=%d err=%v", n, err)
	}

	// CLI list + replay --all + empty list
	var buf bytes.Buffer
	if err := RunDLQ(dir, []string{"list", "--limit", "5"}, &buf); err != nil {
		t.Fatalf("RunDLQ list: %v", err)
	}
	if !strings.Contains(buf.String(), "dlq-102:new") {
		t.Fatalf("expected dlq-102:new in CLI output: %s", buf.String())
	}

	buf.Reset()
	if err := RunDLQ(dir, []string{"replay", "--all"}, &buf); err != nil {
		t.Fatalf("RunDLQ replay --all: %v", err)
	}
	if !strings.Contains(buf.String(), "1") {
		t.Fatalf("expected 1 replayed: %s", buf.String())
	}

	buf.Reset()
	if err := RunDLQ(dir, []string{"list"}, &buf); err != nil {
		t.Fatalf("RunDLQ list empty: %v", err)
	}
	if !strings.Contains(buf.String(), "0 条") {
		t.Fatalf("expected empty message: %s", buf.String())
	}

	// CLI error cases
	for _, bad := range [][]string{
		nil,
		{"unknown"},
		{"list", "--limit"},
		{"list", "--limit", "0"},
		{"list", "--bogus"},
		{"replay"},
		{"replay", "--key"},
		{"replay", "--key", "a", "--all"},
		{"replay", "--bogus"},
	} {
		if err := RunDLQ(dir, bad, &buf); err == nil {
			t.Errorf("expected error for args %v", bad)
		}
	}

	// Nil runner checks
	var nilRunner *Runner
	if _, err := nilRunner.ListDLQ(10); err == nil {
		t.Fatal("expected error for nil runner ListDLQ")
	}
	if _, err := nilRunner.ReplayDLQ("", true); err == nil {
		t.Fatal("expected error for nil runner ReplayDLQ")
	}
}

func TestMQConfig_AuthAndTLSEnvAndOptions(t *testing.T) {
	dir := t.TempDir()
	yamlCfg := `bilibili:
  mid: 42
  interval_seconds: 60
mq:
  enabled: true
  nats_url: "tls://nats.example.com:4222"
  token: "yaml-token"
  tls_ca_file: "/tmp/yaml-ca.pem"
`
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yamlCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NATS_AUTH_TOKEN", "")
	t.Setenv("NATS_TLS_CA_FILE", "")
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MQ.Token != "yaml-token" || cfg.MQ.TLSCAFile != "/tmp/yaml-ca.pem" {
		t.Fatalf("unexpected yaml mq auth: %+v", cfg.MQ)
	}

	// Env overrides YAML
	t.Setenv("NATS_AUTH_TOKEN", "env-token")
	t.Setenv("NATS_TLS_CA_FILE", "/tmp/env-ca.pem")
	cfg, err = LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MQ.Token != "env-token" || cfg.MQ.TLSCAFile != "/tmp/env-ca.pem" {
		t.Fatalf("env override failed: %+v", cfg.MQ)
	}

	t.Setenv("NATS_AUTH_TOKEN", "")
	t.Setenv("NATS_TLS_CA_FILE", "")
	baseOpts := buildNATSOptions(MQConfig{}, nil, nil)
	authOpts := buildNATSOptions(MQConfig{Token: "tok", TLSCAFile: "/tmp/ca.pem"}, func(bool) {}, func() {})
	if len(authOpts) != len(baseOpts)+2 {
		t.Fatalf("expected 2 extra NATS options for token+tls, got base=%d auth=%d", len(baseOpts), len(authOpts))
	}

	// Invalid max_deliver
	badYAML := "bilibili:\n  mid: 42\nmq:\n  max_deliver: -1\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(badYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("expected error for negative max_deliver")
	}
}
