package monitor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Root               string
	Mid                int64
	DisplayName        string
	Interval           time.Duration
	DetailRefreshCount int
	DetailRefreshEvery time.Duration
	PinCheckCount      int
	CatchupSince       time.Time
	CatchupLimit       int
	Webhook            string
	Secret             string
	AppID              string
	AppSecret          string
	SessData           string
	SQLitePath         string
	TranscriptEnabled  bool
	TranscriptTarget   string
	TranscriptTimeout  time.Duration
	TranscriptToken    string
}

type fileConfig struct {
	Bilibili struct {
		Mid                  int64  `yaml:"mid"`
		DisplayName          string `yaml:"display_name"`
		IntervalSeconds      int    `yaml:"interval_seconds"`
		DetailRefreshCount   int    `yaml:"detail_refresh_count"`
		DetailRefreshSeconds int    `yaml:"detail_refresh_seconds"`
		PinCheckCount        int    `yaml:"pin_check_count"`
		CatchupSince         string `yaml:"catchup_since"`
		CatchupLimit         int    `yaml:"catchup_limit"`
	} `yaml:"bilibili"`
	Notification struct {
		Mode  string `yaml:"mode"`
		Group struct {
			WebhookEnv string `yaml:"webhook_env"`
			SecretEnv  string `yaml:"secret_env"`
		} `yaml:"group"`
	} `yaml:"notification"`
	State struct {
		SQLite string `yaml:"sqlite"`
	} `yaml:"state"`
	Transcript struct {
		Enabled        bool   `yaml:"enabled"`
		Target         string `yaml:"target"`
		TimeoutSeconds int    `yaml:"timeout_seconds"`
	} `yaml:"transcript"`
}

func checkEnvPerm(root string) error {
	info, err := os.Stat(filepath.Join(root, ".env"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("无法检查 .env 权限")
	}
	if info.Mode().Perm()&^0o600 != 0 {
		return fmt.Errorf(".env 权限宽于 600，拒绝启动")
	}
	return nil
}

func LoadEnv(root string) {
	b, err := os.ReadFile(filepath.Join(root, ".env"))
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if _, exists := os.LookupEnv(key); !exists {
			if err := os.Setenv(key, val); err != nil {
				return
			}
		}
	}
}

func LoadConfig(root string) (Config, error) {
	if err := checkEnvPerm(root); err != nil {
		return Config{}, err
	}
	LoadEnv(root)
	b, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		return Config{}, fmt.Errorf("读取 config.yaml: %w", err)
	}
	var f fileConfig
	if err := yaml.Unmarshal(b, &f); err != nil {
		return Config{}, fmt.Errorf("config.yaml 无法解析: %w", err)
	}
	if f.Bilibili.Mid <= 0 {
		return Config{}, fmt.Errorf("config.yaml 缺少 bilibili.mid")
	}
	if f.Notification.Mode != "" && f.Notification.Mode != "feishu_group" {
		return Config{}, fmt.Errorf("只支持 feishu_group")
	}
	interval := f.Bilibili.IntervalSeconds
	if interval == 0 {
		interval = 60
	}
	if interval < 20 {
		return Config{}, fmt.Errorf("interval_seconds 不能小于 20")
	}
	refreshEvery := f.Bilibili.DetailRefreshSeconds
	if refreshEvery == 0 {
		refreshEvery = 180
	}
	refreshCount := f.Bilibili.DetailRefreshCount
	if refreshCount == 0 {
		refreshCount = 3
	}
	pinCount := f.Bilibili.PinCheckCount
	if pinCount == 0 {
		pinCount = 8
	}
	limit := f.Bilibili.CatchupLimit
	if limit == 0 {
		limit = 20
	}
	var since time.Time
	if strings.TrimSpace(f.Bilibili.CatchupSince) != "" {
		since, err = time.Parse(time.RFC3339, strings.TrimSpace(f.Bilibili.CatchupSince))
		if err != nil {
			return Config{}, fmt.Errorf("catchup_since 需要 RFC3339 时间: %w", err)
		}
	}
	webhookEnv := f.Notification.Group.WebhookEnv
	if webhookEnv == "" {
		webhookEnv = "FEISHU_WEBHOOK"
	}
	secretEnv := f.Notification.Group.SecretEnv
	if secretEnv == "" {
		secretEnv = "FEISHU_WEBHOOK_SECRET"
	}
	sqlitePath := f.State.SQLite
	if sqlitePath == "" {
		sqlitePath = "var/state.db"
	}
	if !filepath.IsAbs(sqlitePath) {
		sqlitePath = filepath.Join(root, sqlitePath)
	}
	webhook := strings.TrimSpace(os.Getenv(webhookEnv))
	if webhook != "" && !strings.HasPrefix(webhook, "https://open.feishu.cn/open-apis/bot/v2/hook/") {
		return Config{}, fmt.Errorf("飞书 Webhook 地址不正确")
	}
	transcriptTarget := strings.TrimSpace(f.Transcript.Target)
	if envTarget := strings.TrimSpace(os.Getenv("TRANSCRIPT_TARGET")); envTarget != "" {
		transcriptTarget = envTarget
	}
	if transcriptTarget == "" {
		transcriptTarget = "ip://127.0.0.1:19049"
	}
	timeoutSec := f.Transcript.TimeoutSeconds
	if timeoutSec == 0 {
		timeoutSec = 15
	}
	if timeoutSec < 1 {
		return Config{}, fmt.Errorf("transcript.timeout_seconds 不能小于 1")
	}
	return Config{
		Root:               root,
		Mid:                f.Bilibili.Mid,
		DisplayName:        strings.TrimSpace(f.Bilibili.DisplayName),
		Interval:           time.Duration(interval) * time.Second,
		DetailRefreshCount: refreshCount,
		DetailRefreshEvery: time.Duration(refreshEvery) * time.Second,
		PinCheckCount:      pinCount,
		CatchupSince:       since,
		CatchupLimit:       limit,
		Webhook:            webhook,
		Secret:             os.Getenv(secretEnv),
		AppID:              strings.TrimSpace(os.Getenv("FEISHU_APP_ID")),
		AppSecret:          strings.TrimSpace(os.Getenv("FEISHU_APP_SECRET")),
		SessData:           strings.TrimSpace(os.Getenv("BILIBILI_SESSDATA")),
		SQLitePath:         sqlitePath,
		TranscriptEnabled:  f.Transcript.Enabled,
		TranscriptTarget:   transcriptTarget,
		TranscriptTimeout:  time.Duration(timeoutSec) * time.Second,
		TranscriptToken:    strings.TrimSpace(os.Getenv("TRANSCRIPT_API_TOKEN")),
	}, nil
}

func (c Config) Name(author string) string {
	if c.DisplayName != "" {
		return c.DisplayName
	}
	if author != "" {
		return author
	}
	return "博主"
}
