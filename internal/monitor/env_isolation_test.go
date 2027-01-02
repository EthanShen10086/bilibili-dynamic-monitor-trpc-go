package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeAppEnv(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", AppEnvProd, false},
		{"  ", AppEnvProd, false},
		{"prod", AppEnvProd, false},
		{"PROD", AppEnvProd, false},
		{"staging", AppEnvStaging, false},
		{"Staging", AppEnvStaging, false},
		{"dev", AppEnvDev, false},
		{"test", AppEnvTest, false},
		{"qa", "", true},
		{"production", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeAppEnv(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeAppEnv(%q): expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeAppEnv(%q): unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("NormalizeAppEnv(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateEnvIsolation(t *testing.T) {
	const (
		prodHook    = "https://open.feishu.cn/open-apis/bot/v2/" + "hook/prod-hook-0000"
		stagingHook = "https://open.feishu.cn/open-apis/bot/v2/" + "hook/staging-hook-1111"
		otherHook   = "https://open.feishu.cn/open-apis/bot/v2/" + "hook/other-hook-2222"
	)

	t.Setenv("FEISHU_WEBHOOK", prodHook)
	t.Setenv("STAGING_FEISHU_WEBHOOK", stagingHook)

	if err := ValidateEnvIsolation("prod", "nats://127.0.0.1:4222", prodHook); err != nil {
		t.Fatalf("prod should allow prod NATS & webhook, got: %v", err)
	}
	if err := ValidateEnvIsolation("", "nats://127.0.0.1:4222", prodHook); err != nil {
		t.Fatalf("empty env (defaults to prod) should allow prod resources, got: %v", err)
	}

	if err := ValidateEnvIsolation("invalid-env", "", ""); err == nil {
		t.Fatal("expected invalid APP_ENV to be rejected")
	}

	for _, env := range []string{"dev", "staging", "test"} {
		for _, badNATS := range []string{"nats://127.0.0.1:4222", "nats://localhost:4222", "127.0.0.1:4222", "nats://[::1]:4222"} {
			if err := ValidateEnvIsolation(env, badNATS, ""); err == nil {
				t.Errorf("APP_ENV=%s should refuse prod NATS %q", env, badNATS)
			}
		}
		if err := ValidateEnvIsolation(env, "nats://127.0.0.1:14222", ""); err != nil {
			t.Errorf("APP_ENV=%s should allow staging NATS + empty webhook, got: %v", env, err)
		}
		if err := ValidateEnvIsolation(env, "nats://127.0.0.1:14222", stagingHook); err != nil {
			t.Errorf("APP_ENV=%s should allow STAGING_FEISHU_WEBHOOK, got: %v", env, err)
		}
		if err := ValidateEnvIsolation(env, "nats://127.0.0.1:14222", prodHook); err == nil {
			t.Errorf("APP_ENV=%s should refuse prod FEISHU_WEBHOOK", env)
		}
		if err := ValidateEnvIsolation(env, "nats://127.0.0.1:14222", otherHook); err == nil {
			t.Errorf("APP_ENV=%s should refuse unmarked Feishu webhook", env)
		}
	}

	t.Setenv("STAGING_FEISHU_WEBHOOK", prodHook)
	if err := ValidateEnvIsolation("staging", "nats://127.0.0.1:14222", prodHook); err == nil {
		t.Fatal("staging should refuse webhook identical to FEISHU_WEBHOOK")
	}
}

func TestResolveStreamForEnv(t *testing.T) {
	t.Setenv("NATS_STREAM", "")
	t.Setenv("MQ_STREAM_PREFIX", "")

	if got := resolveStreamForEnv(AppEnvProd, ""); got != "BILI_DYNAMIC" {
		t.Fatalf("prod default stream = %q, want BILI_DYNAMIC", got)
	}
	if got := resolveStreamForEnv(AppEnvStaging, ""); got != "BILI_STAGING_DYNAMIC" {
		t.Fatalf("staging default stream = %q, want BILI_STAGING_DYNAMIC", got)
	}
	if got := resolveStreamForEnv(AppEnvStaging, "BILI_DYNAMIC"); got != "BILI_STAGING_DYNAMIC" {
		t.Fatalf("staging prod-named stream override = %q, want BILI_STAGING_DYNAMIC", got)
	}
	if got := resolveStreamForEnv(AppEnvDev, "BILI_CUSTOM_DEV"); got != "BILI_CUSTOM_DEV" {
		t.Fatalf("dev custom stream = %q, want BILI_CUSTOM_DEV", got)
	}

	t.Setenv("MQ_STREAM_PREFIX", "PRE_")
	if got := resolveStreamForEnv(AppEnvProd, "BILI_DYNAMIC"); got != "PRE_BILI_DYNAMIC" {
		t.Fatalf("prod prefixed stream = %q, want PRE_BILI_DYNAMIC", got)
	}
	if got := resolveStreamForEnv(AppEnvStaging, "BILI_STAGING_DYNAMIC"); got != "PRE_BILI_STAGING_DYNAMIC" {
		t.Fatalf("staging prefixed stream = %q, want PRE_BILI_STAGING_DYNAMIC", got)
	}
	t.Setenv("NATS_STREAM", "PRE_ALREADY")
	if got := resolveStreamForEnv(AppEnvStaging, ""); got != "PRE_ALREADY" {
		t.Fatalf("already-prefixed stream = %q, want PRE_ALREADY", got)
	}
}

func TestLoadConfigEnvIsolationAndStagingStream(t *testing.T) {
	const (
		prodHook    = "https://open.feishu.cn/open-apis/bot/v2/" + "hook/prod-test-0000"
		stagingHook = "https://open.feishu.cn/open-apis/bot/v2/" + "hook/staging-test-1111"
	)

	root := t.TempDir()
	stagingCfg := strings.Join([]string{
		"bilibili:",
		"  mid: 322005137",
		"  interval_seconds: 60",
		"notification:",
		"  mode: feishu_group",
		"  group:",
		"    webhook_env: STAGING_FEISHU_WEBHOOK",
		"    secret_env: STAGING_FEISHU_WEBHOOK_SECRET",
		"state:",
		"  sqlite: var/staging-state.db",
		"mq:",
		"  enabled: true",
		"  nats_url: nats://127.0.0.1:14222",
		"  stream: BILI_DYNAMIC",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(root, "config.staging.yaml"), []byte(stagingCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("APP_ENV", "staging")
	t.Setenv("CONFIG_FILE", "config.staging.yaml")
	t.Setenv("FEISHU_WEBHOOK", prodHook)
	t.Setenv("STAGING_FEISHU_WEBHOOK", stagingHook)

	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatalf("LoadConfig(staging) unexpected error: %v", err)
	}
	if cfg.AppEnv != AppEnvStaging {
		t.Fatalf("cfg.AppEnv = %q, want staging", cfg.AppEnv)
	}
	if cfg.MQ.Stream != "BILI_STAGING_DYNAMIC" {
		t.Fatalf("cfg.MQ.Stream = %q, want BILI_STAGING_DYNAMIC", cfg.MQ.Stream)
	}
	if cfg.Webhook != stagingHook {
		t.Fatalf("cfg.Webhook mismatch")
	}

	badNatsCfg := strings.ReplaceAll(stagingCfg, "14222", "4222")
	if err := os.WriteFile(filepath.Join(root, "config.bad-nats.yaml"), []byte(badNatsCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", "config.bad-nats.yaml")
	if _, err := LoadConfig(root); err == nil {
		t.Fatal("LoadConfig(staging) with :4222 NATS should fail")
	}

	t.Setenv("APP_ENV", "bogus")
	t.Setenv("CONFIG_FILE", "config.staging.yaml")
	if _, err := LoadConfig(root); err == nil {
		t.Fatal("LoadConfig with invalid APP_ENV should fail")
	}
}

func TestRedactURLWrapper(t *testing.T) {
	got := RedactURL("https://user:secret@example.com/path?token=abc123&ok=1")
	if strings.Contains(got, "secret") || strings.Contains(got, "abc123") {
		t.Fatalf("RedactURL leaked secrets: %q", got)
	}
}
