package monitor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedactSecretsCoversCredentialShapes(t *testing.T) {
	cases := []struct {
		in     string
		leaked string
	}{
		{"cookie: SESSDATA=abc123def; bili_jct=fff111; DedeUserID=42", "abc123def"},
		{"GET failed https://open.feishu.cn/open-apis/bot/v2/" + "hook/1234abcd-5678-efgh", "1234abcd-5678-efgh"},
		{"lark https://open.larksuite.com/open-apis/bot/v2/" + "hook/lark-hook-9999", "lark-hook-9999"},
		{"rpc error: Authorization: Bearer abcdef123456", "abcdef123456"},
		{"Authorization: Basic dXNlcjpwYXNz", "dXNlcjpwYXNz"},
		{"app_secret: verysecretvalue", "verysecretvalue"},
		{"api_key=AK" + "IA1234567890", "AK" + "IA1234567890"},
		{`{"app_secret": "jsonsecret"}`, "jsonsecret"},
		{"TRANSCRIPT_API_TOKEN = tok_value_123", "tok_value_123"},
		{"password: hunter2secret", "hunter2secret"},
		{"push rejected token " + "gh" + "p_abcdefghijklmnopqrstuvwxyz0123", "gh" + "p_abcdefghijklmnopqrstuvwxyz0123"},
		{"openai " + "sk-" + "abcdefghijklmnopqrstuvwxyz", "sk-" + "abcdefghijklmnopqrstuvwxyz"},
	}
	for _, c := range cases {
		got := RedactSecrets(c.in)
		if strings.Contains(got, c.leaked) {
			t.Errorf("secret leaked: %q -> %q", c.in, got)
		}
		if !strings.Contains(got, "redacted") {
			t.Errorf("no redaction marker: %q -> %q", c.in, got)
		}
	}
	for _, keep := range []string{"Bilibili: 429", "HTTP: network_or_timeout", "token: $TRANSCRIPT_API_TOKEN"} {
		if got := RedactSecrets(keep); got != keep {
			t.Errorf("harmless text changed: %q -> %q", keep, got)
		}
	}
}

func TestEventLogRedactsStructuredDetailsRecursively(t *testing.T) {
	root := t.TempDir()
	Event(root, "list_failed", "upstream said SESSDATA=topsecretcookie")
	Event(root, "send_failed", map[string]any{
		"outer": map[string]any{
			"list":   []any{"Authorization: Bearer nestedbearer99", map[string]any{"app_secret": "deepsecret"}},
			"token":  "maptoken123",
			"reason": "webhook https://open.feishu.cn/open-apis/bot/v2/" + "hook/aaaabbbb-cccc rejected",
		},
		"mid": 322005137,
	})
	Event(root, "send_failed", errors.New("feishu app_secret: errsecret"))
	b, err := os.ReadFile(filepath.Join(root, "var", "events.log"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, leak := range []string{"topsecretcookie", "nestedbearer99", "deepsecret", "maptoken123", "aaaabbbb-cccc", "errsecret"} {
		if strings.Contains(text, leak) {
			t.Errorf("events.log leaked %q:\n%s", leak, text)
		}
	}
	if !strings.Contains(text, "322005137") {
		t.Errorf("non-secret fields must be preserved:\n%s", text)
	}
}

func TestStatusRedactsErrorFieldsOnWriteAndRead(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &app{Config: Config{Root: root}, Now: time.Now}
	a.state = Status{Running: true, LastError: "GET failed Cookie: SESSDATA=statuscookie"}
	a.persistLocked()
	raw, err := os.ReadFile(filepath.Join(root, "var", "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "statuscookie") {
		t.Fatalf("status.json leaked cookie: %s", raw)
	}

	legacy := []byte(`{"running":true,"last_error":"SESSDATA=legacycookie Authorization: Bearer legacybearer"}`)
	if err := os.WriteFile(filepath.Join(root, "var", "status.json"), legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.LastError, "legacycookie") || strings.Contains(got.LastError, "legacybearer") {
		t.Fatalf("ReadStatus leaked: %q", got.LastError)
	}
	text, err := ReadStatusText(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "legacycookie") || strings.Contains(text, "legacybearer") {
		t.Fatalf("CLI status leaked: %s", text)
	}
}

func TestRecoverAndLogSwallowsPanics(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer recoverAndLog("test_component")
		panic("boom SESSDATA=paniccookie")
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("recoverAndLog did not return")
	}
}
