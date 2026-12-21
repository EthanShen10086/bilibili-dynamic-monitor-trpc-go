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
	redactCookie  = regexp.MustCompile(`(?i)(cookie|sessdata|bili_jct|csrf)[^\s]*`)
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
			payload["details"] = details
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