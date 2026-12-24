package monitor

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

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
	if err := appendBoundedLog(file, append(b, '\n')); err != nil {
		return
	}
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
