package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 后端测试补充：SQLite 重启恢复（集成）、events.log 脱敏（安全）。

func TestIntegrationSQLiteRestartRecoversDynamicsAndOutbox(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "var", "state.db")
	st, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	p := post{ID: "opus-1", Author: "史诗级韭菜", PubTS: 1766280000, Text: "现在市场对物业股的态度", Summary: "物业股"}
	if err := st.Save(row{post: p, Hash: "h1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Enqueue("new", p, post{}); err != nil {
		t.Fatal(err)
	}
	if err := st.Enqueue("new", p, post{}); err != nil { // 重复入队应被主键去重
		t.Fatal(err)
	}
	if err := st.SetMeta("boot", "1"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	got, ok, err := st2.Get(p.ID)
	if err != nil || !ok || got.Text != p.Text || got.Hash != "h1" {
		t.Fatalf("dynamic not recovered: %+v ok=%v err=%v", got, ok, err)
	}
	if v, _ := st2.Meta("boot"); v != "1" {
		t.Fatalf("meta not recovered: %q", v)
	}
	jobs, err := st2.Jobs()
	if err != nil || len(jobs) != 1 || jobs[0].Current.ID != p.ID || jobs[0].Kind != "new" {
		t.Fatalf("outbox not recovered: %+v err=%v", jobs, err)
	}
	if err := st2.Ack(p.ID, "new", "h1", ""); err != nil {
		t.Fatal(err)
	}
	if n, _ := st2.Pending(); n != 0 {
		t.Fatalf("outbox not cleared after ack: %d", n)
	}
	if err := st2.Close(); err != nil {
		t.Fatal(err)
	}
	st3, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st3.Close()
	if n, _ := st3.Pending(); n != 0 {
		t.Fatalf("acked item reappeared after restart: %d", n)
	}
	if got, _, _ := st3.Get(p.ID); !got.Delivered || got.NotifiedHash != "h1" {
		t.Fatalf("ack state not persisted: %+v", got)
	}
}

func TestSecurityEventsLogRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	Event(dir, "send_failed", map[string]any{
		"reason": "POST https://open.feishu.cn/open-apis/bot/v2/hook/hook-secret-123 failed; FEISHU_APP_SECRET=app-secret-456 Cookie: SESSDATA=cookie-789",
		"nested": []any{map[string]any{"authorization": "Bearer bearer-secret-000"}},
	})
	Event(dir, "auth_failed", "authorization: Bearer bearer-secret-111 TRANSCRIPT_API_TOKEN=token-222")
	b, err := os.ReadFile(filepath.Join(dir, "var", "events.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"hook-secret-123", "app-secret-456", "cookie-789", "bearer-secret-000", "bearer-secret-111", "token-222"} {
		if strings.Contains(string(b), s) {
			t.Errorf("events.log leaks %s:\n%s", s, b)
		}
	}
}
