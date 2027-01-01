//go:build darwin

package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Service dispatches install/start/stop/health to launchctl; a fake launchctl and
// a temp HOME keep the live LaunchAgent untouched.
func TestServiceDispatchWithFakeLaunchctl(t *testing.T) {
	logPath := fakeLaunchctl(t, false, false)
	root := fakeRoot(t)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("bilibili:\n  mid: 1\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Service(root, "install"); err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := Service(root, "stop"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := Service(root, "start"); err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = Service(root, "health") // status file absent: error is expected, dispatch is covered
	if err := Service(root, "bogus"); err == nil || !strings.Contains(err.Error(), "用法") {
		t.Fatalf("unknown action = %v", err)
	}
	if err := Service(t.TempDir(), "install"); err == nil || !strings.Contains(err.Error(), "make build") {
		t.Fatalf("install without dist/monitor = %v", err)
	}
	calls := strings.Join(readCalls(t, logPath), "\n")
	if !strings.Contains(calls, "bootstrap") || !strings.Contains(calls, "disable") {
		t.Fatalf("expected bootstrap and disable calls, got:\n%s", calls)
	}

	// launchd status line variants.
	if line := serviceManagerLine(); !strings.HasPrefix(line, "launchd 任务：") {
		t.Fatalf("service manager line = %q", line)
	}
}
