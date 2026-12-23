package monitor

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

var (
	redactWebhook = regexp.MustCompile(`(?i)https?://[^\s]*feishu[^\s]*`)
	redactCookie  = regexp.MustCompile(`(?i)(cookie|sessdata|bili_jct|csrf|api[_-]?key|app[_-]?secret)\s*[=:]?\s*[^\s,;"']+`)
	redactBearer  = regexp.MustCompile(`(?i)(authorization|bearer)[^\n]*`)
	redactToken   = regexp.MustCompile(`(?i)(TRANSCRIPT_API_TOKEN|LLM_API_KEY|token)\s*[=:]\s*[^\s,;"']+`)
)

func safeLogReason(err error) string {
	if err == nil {
		return ""
	}
	return safeLogString(err.Error())
}

func safeLogString(s string) string {
	s = redactWebhook.ReplaceAllString(s, "[redacted-url]")
	s = redactCookie.ReplaceAllString(s, "[redacted-credential]")
	s = redactBearer.ReplaceAllString(s, "[redacted-credential]")
	s = redactToken.ReplaceAllString(s, "[redacted-token]")
	return s
}

// Event appends a bounded JSON line to var/events.log (same rotation limits as launchd logs).
func Event(root, name string, details any) {
	file := filepath.Join(root, "var", "events.log")
	payload := map[string]any{
		"time":  time.Now().UTC().Format(time.RFC3339Nano),
		"event": name,
	}
	if details != nil {
		switch v := details.(type) {
		case string:
			payload["details"] = safeLogString(v)
		case error:
			payload["details"] = safeLogReason(v)
		default:
			payload["details"] = sanitizeDetails(details)
		}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_ = appendBoundedLog(file, append(b, '\n'))
}

const boundedChunk = 64 * 1024

var boundedMu sync.Mutex

func appendBoundedLog(file string, p []byte) error {
	boundedMu.Lock()
	defer boundedMu.Unlock()
	if len(p) > boundedChunk {
		p = p[len(p)-boundedChunk:]
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := RotateLog(file, logLimit, logKeep); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(p)
	return errors.Join(werr, f.Close())
}

// sanitizeDetails 递归脱敏结构化事件里的字符串字段，保证 map / 切片形式的 details 也不会把密钥写进 events.log。
func sanitizeDetails(v any) any {
	switch t := v.(type) {
	case string:
		return safeLogString(t)
	case error:
		return safeLogReason(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = sanitizeDetails(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = sanitizeDetails(item)
		}
		return out
	case []string:
		out := make([]string, len(t))
		for i, item := range t {
			out[i] = safeLogString(item)
		}
		return out
	default:
		return v
	}
}
