package monitor

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultLogMaxBytes   int64 = 10 << 20
	defaultLogMaxBackups       = 5
	defaultLogMaxAge           = 14 * 24 * time.Hour
)

// RotatingWriter is a thread-safe file writer that rotates via copy-truncate
// when the active file reaches MaxBytes, retains up to MaxBackups rotated files,
// and prunes rotated backups older than MaxAge.
type RotatingWriter struct {
	Path       string
	MaxBytes   int64
	MaxBackups int
	MaxAge     time.Duration
	Now        func() time.Time

	mu sync.Mutex
}

// NewRotatingWriter returns a RotatingWriter with production defaults (10 MB, 5 backups, 14 days).
func NewRotatingWriter(path string) *RotatingWriter {
	return &RotatingWriter{
		Path:       path,
		MaxBytes:   defaultLogMaxBytes,
		MaxBackups: defaultLogMaxBackups,
		MaxAge:     defaultLogMaxAge,
		Now:        time.Now,
	}
}

func (w *RotatingWriter) limits() (int64, int, time.Duration) {
	maxBytes := w.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultLogMaxBytes
	}
	maxBackups := w.MaxBackups
	if maxBackups < 1 {
		maxBackups = defaultLogMaxBackups
	}
	maxAge := w.MaxAge
	if maxAge <= 0 {
		maxAge = defaultLogMaxAge
	}
	return maxBytes, maxBackups, maxAge
}

func (w *RotatingWriter) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Write appends p to the active log file, rotating first when the size threshold is reached.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(w.Path), 0o755); err != nil {
		return 0, err
	}
	maxBytes, maxBackups, maxAge := w.limits()
	if err := rotateAndPrune(w.Path, maxBytes, maxBackups, maxAge, w.now()); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(w.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	n, writeErr := f.Write(p)
	closeErr := f.Close()
	if writeErr != nil {
		return n, writeErr
	}
	return n, closeErr
}

// Rotate checks the active file and performs rotation and backup pruning if needed.
func (w *RotatingWriter) Rotate() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	maxBytes, maxBackups, maxAge := w.limits()
	return rotateAndPrune(w.Path, maxBytes, maxBackups, maxAge, w.now())
}

// Close implements io.Closer.
func (w *RotatingWriter) Close() error {
	return nil
}

func rotateAndPrune(path string, limit int64, keep int, maxAge time.Duration, now time.Time) error {
	if err := rotateCopyTruncate(path, limit, keep); err != nil {
		return err
	}
	return pruneOldBackups(path, keep, maxAge, now)
}

func rotateCopyTruncate(path string, limit int64, keep int) error {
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
	if err := shiftBackups(path, keep); err != nil {
		return err
	}
	if err := copyFileToBackup(path, path+".1"); err != nil {
		return err
	}
	return os.Truncate(path, 0)
}

func shiftBackups(path string, keep int) error {
	if err := os.Remove(path + "." + strconv.Itoa(keep)); err != nil && !os.IsNotExist(err) {
		return err
	}
	for i := keep - 1; i >= 1; i-- {
		from := path + "." + strconv.Itoa(i)
		to := path + "." + strconv.Itoa(i+1)
		if _, err := os.Stat(from); err != nil {
			continue
		}
		if err := os.Remove(to); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return nil
}

func copyFileToBackup(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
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
	return closeDst
}

func pruneOldBackups(path string, keep int, maxAge time.Duration, now time.Time) error {
	dir := filepath.Dir(path)
	prefix := filepath.Base(path) + "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	cutoff := now.Add(-maxAge)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), prefix))
		if err != nil || idx < 1 {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		if idx > keep {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		if maxAge <= 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}
