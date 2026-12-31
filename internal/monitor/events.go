package monitor

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"time"
)

// Event appends a bounded JSON line to var/events.log with automatic size/age rotation.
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

var (
	boundedMu      sync.Mutex
	boundedWriters = map[string]*RotatingWriter{}
)

func writerForLog(file string) *RotatingWriter {
	boundedMu.Lock()
	defer boundedMu.Unlock()
	if w, ok := boundedWriters[file]; ok {
		return w
	}
	w := NewRotatingWriter(file)
	boundedWriters[file] = w
	return w
}

func appendBoundedLog(file string, p []byte) error {
	if len(p) > boundedChunk {
		p = p[len(p)-boundedChunk:]
	}
	_, err := writerForLog(file).Write(p)
	return err
}
