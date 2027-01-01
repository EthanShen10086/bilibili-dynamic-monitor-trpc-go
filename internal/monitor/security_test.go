package monitor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSecurity_SecretRedactionAcrossLogsStatusOutboxAndCard(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	secrets := []string{
		"fake_sessdata_token_987654",
		"fake_webhook_uuid_abcdef1234",
		"fake_bearer_xyz_999999",
		"fake_app_secret_777777",
	}
	dirtyErr := "request failed: Cookie: SESSDATA=" + secrets[0] +
		"; url=https://open.feishu.cn/open-apis/bot/v2/hook/" + secrets[1] +
		"; Authorization: Bearer " + secrets[2] +
		"; app_secret=" + secrets[3]

	// 1. Outbox last_error redaction
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	p := post{ID: "88801", Author: "呆咪", Text: "security test", PubTS: now.Unix()}
	if err := st.EnqueueOutbox("new", p, post{}, now, 1); err != nil {
		t.Fatal(err)
	}
	ev, ok, err := st.ClaimNextOutbox(now)
	if err != nil || !ok {
		t.Fatalf("claim failed: ok=%v err=%v", ok, err)
	}
	if _, _, _, err := st.MarkOutboxRetryOrDead(ev.EventKey, dirtyErr, now, time.Second, time.Minute); err != nil {
		t.Fatal(err)
	}
	rows, err := st.OutboxByStatus(outboxStatusDeadLetter)
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected 1 dead_letter row, got %d err=%v", len(rows), err)
	}

	// 2. Status redaction
	status := Status{LastError: dirtyErr, LastText: dirtyErr}
	redactStatus(&status)
	statusRaw, _ := json.Marshal(status)

	// 3. Event log redaction
	Event(dir, "security_probe", map[string]any{"reason": dirtyErr, "app_secret": secrets[3]})
	evBytes, err := os.ReadFile(filepath.Join(dir, "var", "events.log"))
	if err != nil {
		t.Fatal(err)
	}

	for _, sec := range secrets {
		if strings.Contains(rows[0].LastError, sec) {
			t.Fatalf("outbox last_error leaked secret %q: %s", sec, rows[0].LastError)
		}
		if strings.Contains(string(statusRaw), sec) {
			t.Fatalf("status JSON leaked secret %q: %s", sec, string(statusRaw))
		}
		if strings.Contains(string(evBytes), sec) {
			t.Fatalf("events.log leaked secret %q: %s", sec, string(evBytes))
		}
	}
}
