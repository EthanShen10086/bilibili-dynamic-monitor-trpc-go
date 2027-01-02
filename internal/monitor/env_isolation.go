package monitor

import (
	"fmt"
	"os"
	"strings"

	"github.com/EthanShen10086/bilibili-common-go/natsutil"
)

const (
	AppEnvProd    = "prod"
	AppEnvStaging = "staging"
	AppEnvDev     = "dev"
	AppEnvTest    = "test"

	defaultProdStream    = "BILI_DYNAMIC"
	defaultStagingStream = "BILI_STAGING_DYNAMIC"
)

// NormalizeAppEnv normalizes raw APP_ENV values, defaulting empty values to "prod".
func NormalizeAppEnv(raw string) (string, error) {
	env := strings.ToLower(strings.TrimSpace(raw))
	if env == "" {
		return AppEnvProd, nil
	}
	switch env {
	case AppEnvProd, AppEnvStaging, AppEnvDev, AppEnvTest:
		return env, nil
	default:
		return "", fmt.Errorf("无效的 APP_ENV %q（仅支持 prod|staging|dev|test）", raw)
	}
}

// ValidateEnvIsolation enforces hard environment isolation when APP_ENV is non-prod
// (dev, staging, or test):
//   - Refuses default production NATS endpoint (:4222) unless a dedicated non-prod
//     NATS URL/port is configured (or natsURL is empty when MQ is disabled).
//   - Refuses production Feishu webhooks; non-prod runs may only send to a webhook
//     explicitly bound via STAGING_FEISHU_WEBHOOK (and never identical to FEISHU_WEBHOOK).
func ValidateEnvIsolation(env, natsURL, feishuWebhook string) error {
	normalized, err := NormalizeAppEnv(env)
	if err != nil {
		return err
	}
	if normalized == AppEnvProd {
		return nil
	}
	if trimmedNATS := strings.TrimSpace(natsURL); trimmedNATS != "" && natsutil.IsDefaultLiveNATSURL(trimmedNATS) {
		return fmt.Errorf(
			"环境隔离拦截：APP_ENV=%s 禁止连接生产默认 NATS (%s)，请改用独立测试端口（例如 nats://127.0.0.1:14222）",
			normalized,
			RedactURL(trimmedNATS),
		)
	}
	if hook := strings.TrimSpace(feishuWebhook); hook != "" {
		prodHook := strings.TrimSpace(os.Getenv("FEISHU_WEBHOOK"))
		if prodHook != "" && hook == prodHook {
			return fmt.Errorf(
				"环境隔离拦截：APP_ENV=%s 禁止使用生产 FEISHU_WEBHOOK，请在独立测试群配置 STAGING_FEISHU_WEBHOOK",
				normalized,
			)
		}
		stagingHook := strings.TrimSpace(os.Getenv("STAGING_FEISHU_WEBHOOK"))
		if stagingHook == "" || hook != stagingHook {
			return fmt.Errorf(
				"环境隔离拦截：APP_ENV=%s 仅允许使用显式声明的 STAGING_FEISHU_WEBHOOK（禁止误推生产飞书群）",
				normalized,
			)
		}
	}
	return nil
}

func resolveStreamForEnv(appEnv, rawStream string) string {
	stream := strings.TrimSpace(rawStream)
	if envStream := strings.TrimSpace(os.Getenv("NATS_STREAM")); envStream != "" {
		stream = envStream
	}
	prefix := strings.TrimSpace(os.Getenv("MQ_STREAM_PREFIX"))
	if appEnv == AppEnvProd {
		stream = defaultStr(stream, defaultProdStream)
		if prefix != "" && !strings.HasPrefix(stream, prefix) {
			return prefix + stream
		}
		return stream
	}
	if stream == "" || strings.EqualFold(stream, defaultProdStream) {
		stream = defaultStagingStream
	}
	if prefix != "" && !strings.HasPrefix(stream, prefix) {
		return prefix + stream
	}
	return stream
}
