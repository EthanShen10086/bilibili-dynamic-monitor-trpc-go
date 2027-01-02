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
	AppEnv             string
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
	BiliJCT            string
	RefreshToken       string
	SyncEnvPath        string
	Cookie             string
	SQLitePath         string
	TranscriptEnabled  bool
	TranscriptTarget   string
	TranscriptTimeout  time.Duration
	TranscriptToken    string
	MQ                 MQConfig
	QuietHours         QuietHoursConfig
}

// QuietHoursConfig slows anonymous polling overnight (Asia/Shanghai by default)
// to cut request volume while staying under the 5-minute timeliness ceiling.
type QuietHoursConfig struct {
	Enabled  bool
	Location *time.Location
	StartMin int // minutes after local midnight
	EndMin   int
	Interval time.Duration
}

// MQConfig configures optional NATS JetStream delivery on top of SQLite Outbox.
type MQConfig struct {
	Enabled    bool
	NatsURL    string
	Stream     string
	Subject    string
	DLQSubject string
	Durable    string
	MaxDeliver int
	Token      string
	TLSCAFile  string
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
	MQ struct {
		Enabled    bool   `yaml:"enabled"`
		NatsURL    string `yaml:"nats_url"`
		Stream     string `yaml:"stream"`
		Subject    string `yaml:"subject"`
		DLQSubject string `yaml:"dlq_subject"`
		Durable    string `yaml:"durable"`
		MaxDeliver int    `yaml:"max_deliver"`
		Token      string `yaml:"token"`
		TLSCAFile  string `yaml:"tls_ca_file"`
	} `yaml:"mq"`
	QuietHours struct {
		Enabled         *bool  `yaml:"enabled"`
		Timezone        string `yaml:"timezone"`
		Start           string `yaml:"start"`
		End             string `yaml:"end"`
		IntervalSeconds int    `yaml:"interval_seconds"`
	} `yaml:"quiet_hours"`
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

func defaultInt(v, fallback int) int {
	if v == 0 {
		return fallback
	}
	return v
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func loadBiliRefreshToken() string {
	if v := strings.TrimSpace(os.Getenv("BILIBILI_REFRESH_TOKEN")); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("BILIBILI_AC_TIME_VALUE"))
}

func parseCatchupSince(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	since, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("catchup_since 需要 RFC3339 时间: %w", err)
	}
	return since, nil
}

func resolveMQConfig(f fileConfig, appEnv string) (MQConfig, error) {
	natsURL := strings.TrimSpace(f.MQ.NatsURL)
	if envURL := strings.TrimSpace(os.Getenv("NATS_URL")); envURL != "" {
		natsURL = envURL
	}
	maxDeliver := defaultInt(f.MQ.MaxDeliver, defaultOutboxMaxAttempts)
	if maxDeliver < 1 {
		return MQConfig{}, fmt.Errorf("mq.max_deliver 不能小于 1")
	}
	token := strings.TrimSpace(f.MQ.Token)
	if envToken := strings.TrimSpace(os.Getenv("NATS_AUTH_TOKEN")); envToken != "" {
		token = envToken
	}
	tlsCA := strings.TrimSpace(f.MQ.TLSCAFile)
	if envCA := strings.TrimSpace(os.Getenv("NATS_TLS_CA_FILE")); envCA != "" {
		tlsCA = envCA
	}
	return MQConfig{
		Enabled:    f.MQ.Enabled,
		NatsURL:    defaultStr(natsURL, "nats://127.0.0.1:4222"),
		Stream:     resolveStreamForEnv(appEnv, f.MQ.Stream),
		Subject:    defaultStr(strings.TrimSpace(f.MQ.Subject), "bili.dynamic.events"),
		DLQSubject: defaultStr(strings.TrimSpace(f.MQ.DLQSubject), "bili.dlq.dynamic"),
		Durable:    defaultStr(strings.TrimSpace(f.MQ.Durable), "dynamic-feishu-deliverer"),
		MaxDeliver: maxDeliver,
		Token:      token,
		TLSCAFile:  tlsCA,
	}, nil
}

func resolveTranscriptConfig(f fileConfig) (string, time.Duration, error) {
	target := strings.TrimSpace(f.Transcript.Target)
	if envTarget := strings.TrimSpace(os.Getenv("TRANSCRIPT_TARGET")); envTarget != "" {
		target = envTarget
	}
	target = defaultStr(target, "ip://127.0.0.1:19049")
	timeoutSec := defaultInt(f.Transcript.TimeoutSeconds, 15)
	if timeoutSec < 1 {
		return "", 0, fmt.Errorf("transcript.timeout_seconds 不能小于 1")
	}
	return target, time.Duration(timeoutSec) * time.Second, nil
}

func LoadConfig(root string) (Config, error) {
	if err := checkEnvPerm(root); err != nil {
		return Config{}, err
	}
	LoadEnv(root)
	appEnv, err := NormalizeAppEnv(os.Getenv("APP_ENV"))
	if err != nil {
		return Config{}, err
	}
	cfgFile := defaultStr(strings.TrimSpace(os.Getenv("CONFIG_FILE")), "config.yaml")
	cfgPath := cfgFile
	if !filepath.IsAbs(cfgPath) {
		cfgPath = filepath.Join(root, cfgPath)
	}
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		return Config{}, fmt.Errorf("读取 %s: %w", cfgFile, err)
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
	interval := defaultInt(f.Bilibili.IntervalSeconds, 60)
	if interval < 20 {
		return Config{}, fmt.Errorf("interval_seconds 不能小于 20")
	}
	since, err := parseCatchupSince(f.Bilibili.CatchupSince)
	if err != nil {
		return Config{}, err
	}
	webhookEnv := defaultStr(f.Notification.Group.WebhookEnv, "FEISHU_WEBHOOK")
	secretEnv := defaultStr(f.Notification.Group.SecretEnv, "FEISHU_WEBHOOK_SECRET")
	sqlitePath := defaultStr(f.State.SQLite, "var/state.db")
	if !filepath.IsAbs(sqlitePath) {
		sqlitePath = filepath.Join(root, sqlitePath)
	}
	webhook := strings.TrimSpace(os.Getenv(webhookEnv))
	if webhook != "" && !strings.HasPrefix(webhook, "https://open.feishu.cn/open-apis/bot/v2/hook/") {
		return Config{}, fmt.Errorf("飞书 Webhook 地址不正确")
	}
	transcriptTarget, transcriptTimeout, err := resolveTranscriptConfig(f)
	if err != nil {
		return Config{}, err
	}
	quietCfg, err := resolveQuietHours(f.QuietHours.Enabled, f.QuietHours.Timezone, f.QuietHours.Start, f.QuietHours.End, f.QuietHours.IntervalSeconds)
	if err != nil {
		return Config{}, err
	}
	mqCfg, err := resolveMQConfig(f, appEnv)
	if err != nil {
		return Config{}, err
	}
	natsCheckURL := ""
	if mqCfg.Enabled {
		natsCheckURL = mqCfg.NatsURL
	}
	if err := ValidateEnvIsolation(appEnv, natsCheckURL, webhook); err != nil {
		return Config{}, err
	}
	return Config{
		Root:               root,
		AppEnv:             appEnv,
		Mid:                f.Bilibili.Mid,
		DisplayName:        strings.TrimSpace(f.Bilibili.DisplayName),
		Interval:           time.Duration(interval) * time.Second,
		DetailRefreshCount: defaultInt(f.Bilibili.DetailRefreshCount, 3),
		DetailRefreshEvery: time.Duration(defaultInt(f.Bilibili.DetailRefreshSeconds, 180)) * time.Second,
		PinCheckCount:      defaultInt(f.Bilibili.PinCheckCount, 8),
		CatchupSince:       since,
		CatchupLimit:       defaultInt(f.Bilibili.CatchupLimit, 20),
		Webhook:            webhook,
		Secret:             os.Getenv(secretEnv),
		AppID:              strings.TrimSpace(os.Getenv("FEISHU_APP_ID")),
		AppSecret:          strings.TrimSpace(os.Getenv("FEISHU_APP_SECRET")),
		SessData:           strings.TrimSpace(os.Getenv("BILIBILI_SESSDATA")),
		BiliJCT:            strings.TrimSpace(os.Getenv("BILIBILI_BILI_JCT")),
		RefreshToken:       loadBiliRefreshToken(),
		SyncEnvPath:        strings.TrimSpace(os.Getenv("BILIBILI_SYNC_ENV_PATH")),
		Cookie:             strings.TrimSpace(os.Getenv("BILIBILI_COOKIE")),
		SQLitePath:         sqlitePath,
		TranscriptEnabled:  f.Transcript.Enabled,
		TranscriptTarget:   transcriptTarget,
		TranscriptTimeout:  transcriptTimeout,
		TranscriptToken:    strings.TrimSpace(os.Getenv("TRANSCRIPT_API_TOKEN")),
		MQ:                 mqCfg,
		QuietHours:         quietCfg,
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
