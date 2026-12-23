package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeLogStringRedactsWebhook(t *testing.T) {
	in := "dial https://open.feishu.cn/open-apis/bot/v2/hook/secret-token failed"
	out := safeLogString(in)
	if strings.Contains(out, "hook/secret") {
		t.Fatalf("webhook leaked: %s", out)
	}
	if !strings.Contains(out, "[redacted-url]") {
		t.Fatalf("expected redaction: %s", out)
	}
}

func TestEventWritesBoundedLog(t *testing.T) {
	dir := t.TempDir()
	Event(dir, "list_ok", map[string]any{"count": 3})
	b, err := os.ReadFile(filepath.Join(dir, "var", "events.log"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, `"event":"list_ok"`) || !strings.Contains(text, `"count":3`) {
		t.Fatalf("unexpected line %s", text)
	}
}

func TestAppendBoundedLogRespectsRotationLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.log")
	large := make([]byte, logLimit+1024)
	for i := range large {
		large[i] = 'x'
	}
	if err := os.WriteFile(path, large, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := appendBoundedLog(path, []byte("tail\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > logLimit+64 {
		t.Fatalf("log too large after rotate: %d", info.Size())
	}
}
