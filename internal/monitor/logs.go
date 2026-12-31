package monitor

import (
	"context"
	"path/filepath"
	"time"
)

const (
	logLimit  = defaultLogMaxBytes
	logKeep   = defaultLogMaxBackups
	logMaxAge = defaultLogMaxAge
)

// RotateLog copies a full log aside, truncates the active file in place, and prunes expired backups.
// launchd keeps the original file open, so rename would leave new output on the old inode.
func RotateLog(path string, limit int64, keep int) error {
	return rotateAndPrune(path, limit, keep, logMaxAge, time.Now())
}

// WatchLogs rotates launchd log files while the sender is running.
func WatchLogs(ctx context.Context, root string) {
	writers := []*RotatingWriter{
		NewRotatingWriter(filepath.Join(root, "var", "monitor.log")),
		NewRotatingWriter(filepath.Join(root, "var", "monitor.err.log")),
		NewRotatingWriter(filepath.Join(root, "var", "events.log")),
	}
	rotate := func() {
		for _, w := range writers {
			if err := w.Rotate(); err != nil {
				continue
			}
		}
	}
	rotate()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			rotate()
			return
		case <-ticker.C:
			rotate()
		}
	}
}
