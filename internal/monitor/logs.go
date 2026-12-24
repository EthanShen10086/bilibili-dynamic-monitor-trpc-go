package monitor

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const (
	logLimit = 2 << 20
	logKeep  = 3
)

// RotateLog copies a full log aside and truncates the active file in place.
// launchd keeps the original file open, so rename would leave new output on the old inode.
func RotateLog(path string, limit int64, keep int) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if limit <= 0 || info.Size() < limit {
		return nil
	}
	if keep < 1 {
		keep = 1
	}
	if err := os.Remove(path + "." + strconv.Itoa(keep)); err != nil && !os.IsNotExist(err) {
		return err
	}
	for i := keep - 1; i >= 1; i-- {
		from := path + "." + strconv.Itoa(i)
		to := path + "." + strconv.Itoa(i+1)
		if _, err := os.Stat(from); err == nil {
			if err := os.Remove(to); err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := os.Rename(from, to); err != nil {
				return err
			}
		}
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(path+".1", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		logClose(src.Close())
		return err
	}
	_, copyErr := io.Copy(dst, src)
	closeSrc := src.Close()
	closeDst := dst.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeSrc != nil {
		return closeSrc
	}
	if closeDst != nil {
		return closeDst
	}
	return os.Truncate(path, 0)
}

// WatchLogs rotates launchd log files while the sender is running.
func WatchLogs(ctx context.Context, root string) {
	rotate := func() {
		for _, name := range []string{"monitor.log", "monitor.err.log", "events.log"} {
			if err := RotateLog(filepath.Join(root, "var", name), logLimit, logKeep); err != nil {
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
