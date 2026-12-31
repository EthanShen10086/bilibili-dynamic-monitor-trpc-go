package monitor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRotatingWriterRotatesAndCapsBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.log")
	w := &RotatingWriter{
		Path:       path,
		MaxBytes:   64,
		MaxBackups: 5,
		MaxAge:     14 * 24 * time.Hour,
	}
	chunk := []byte(strings.Repeat("a", 70) + "\n")
	for i := 0; i < 8; i++ {
		if _, err := w.Write(chunk); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	for i := 1; i <= 5; i++ {
		if _, err := os.Stat(fmt.Sprintf("%s.%d", path, i)); err != nil {
			t.Fatalf("expected backup .%d: %v", i, err)
		}
	}
	if _, err := os.Stat(path + ".6"); !os.IsNotExist(err) {
		t.Fatalf("backup .6 should have been pruned, err=%v", err)
	}
}

func TestRotatingWriterPrunesExpiredBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "monitor.log")
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	w := &RotatingWriter{
		Path:       path,
		MaxBytes:   100,
		MaxBackups: 5,
		MaxAge:     14 * 24 * time.Hour,
		Now:        func() time.Time { return now },
	}
	oldFile := path + ".2"
	freshFile := path + ".1"
	if err := os.WriteFile(oldFile, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshFile, []byte("fresh"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := now.Add(-15 * 24 * time.Hour)
	freshTime := now.Add(-2 * 24 * time.Hour)
	if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(freshFile, freshTime, freshTime); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expired backup .2 should be pruned, err=%v", err)
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("fresh backup .1 should remain: %v", err)
	}
}

func TestRotatingWriterConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "concurrent.log")
	w := &RotatingWriter{
		Path:       path,
		MaxBytes:   256,
		MaxBackups: 5,
		MaxAge:     14 * 24 * time.Hour,
	}
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_, _ = fmt.Fprintf(w, "g=%d i=%d payload=0123456789abcdef\n", id, i)
			}
		}(g)
	}
	wg.Wait()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("active log missing after concurrent writes: %v", err)
	}
}
