//go:build darwin

package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLaunchctl installs a fake launchctl at the front of PATH. It records every
// invocation and mimics macOS behaviour: a disabled job cannot be bootstrapped.
// The real launchctl and the live LaunchAgent are never touched; HOME is
// redirected to a temp dir so the plist is written there.
func fakeLaunchctl(t *testing.T, initiallyLoaded, initiallyDisabled bool) (logPath string) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath = filepath.Join(dir, "calls.log")
	if initiallyLoaded {
		os.WriteFile(filepath.Join(state, "loaded"), nil, 0o644)
	}
	if initiallyDisabled {
		os.WriteFile(filepath.Join(state, "disabled"), nil, 0o644)
	}
	script := `#!/bin/sh
echo "$*" >> "$FAKE_LAUNCHCTL_LOG"
S="$FAKE_LAUNCHCTL_STATE"
case "$1" in
  print)
    [ -f "$S/loaded" ] && exit 0 || exit 113 ;;
  disable)
    : > "$S/disabled"; exit 0 ;;
  enable)
    rm -f "$S/disabled"; exit 0 ;;
  bootout)
    rm -f "$S/loaded"; exit 0 ;;
  bootstrap)
    if [ -f "$S/disabled" ]; then
      echo "Bootstrap failed: 5: Input/output error (job is disabled)" >&2
      exit 5
    fi
    : > "$S/loaded"; exit 0 ;;
  kickstart)
    exit 0 ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LAUNCHCTL_LOG", logPath)
	t.Setenv("FAKE_LAUNCHCTL_STATE", state)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", filepath.Join(dir, "home"))
	return logPath
}

func fakeRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dist", "monitor"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func readCalls(t *testing.T, logPath string) []string {
	t.Helper()
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func subcommands(calls []string) []string {
	var out []string
	for _, c := range calls {
		out = append(out, strings.Fields(c)[0])
	}
	return out
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// stop disables the LaunchAgent; a later install must re-enable it before bootstrap.
func TestInstallAfterStopEnablesBeforeBootstrap(t *testing.T) {
	logPath := fakeLaunchctl(t, true, false)
	root := fakeRoot(t)

	if err := stopService(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	before := len(readCalls(t, logPath))
	if err := installService(root); err != nil {
		t.Fatalf("install after stop failed: %v", err)
	}
	calls := readCalls(t, logPath)
	subs := subcommands(calls[before:])
	t.Logf("stop calls:    %v", subcommands(calls[:before]))
	t.Logf("install calls: %v", subs)
	e, b := indexOf(subs, "enable"), indexOf(subs, "bootstrap")
	if e < 0 || b < 0 {
		t.Fatalf("install must call both enable and bootstrap, got %v", subs)
	}
	if e > b {
		t.Fatalf("enable must run before bootstrap, got %v", subs)
	}
	if _, err := os.Stat(plistPath()); err != nil {
		t.Fatalf("plist not written to temp HOME: %v", err)
	}
}

func TestInstallWhenDisabledAndUnloadedEnablesBeforeBootstrap(t *testing.T) {
	logPath := fakeLaunchctl(t, false, true)
	root := fakeRoot(t)
	if err := installService(root); err != nil {
		t.Fatalf("install on disabled job failed: %v", err)
	}
	subs := subcommands(readCalls(t, logPath))
	t.Logf("install calls: %v", subs)
	e, b := indexOf(subs, "enable"), indexOf(subs, "bootstrap")
	if e < 0 || b < 0 || e > b {
		t.Fatalf("enable must run before bootstrap, got %v", subs)
	}
}

func TestStartAfterStopEnablesBeforeBootstrap(t *testing.T) {
	logPath := fakeLaunchctl(t, true, false)
	if err := stopService(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	before := len(readCalls(t, logPath))
	if err := startService(); err != nil {
		t.Fatalf("start after stop failed: %v", err)
	}
	subs := subcommands(readCalls(t, logPath)[before:])
	t.Logf("start calls:   %v", subs)
	e, b := indexOf(subs, "enable"), indexOf(subs, "bootstrap")
	if e < 0 || b < 0 || e > b {
		t.Fatalf("enable must run before bootstrap, got %v", subs)
	}
}
