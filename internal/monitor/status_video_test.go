package monitor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrepareHydratesLastVideoFromStore(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 1\n  interval_seconds: 60\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(filepath.Join(dir, "var", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	video := post{
		ID:       "1283927035171831824",
		Summary:  "【直播回放】每周聊聊天 2026年12月20日19点场",
		Text:     "【直播回放】每周聊聊天 2026年12月20日19点场",
		PubTS:    1797775958,
		Video:    true,
		Duration: 8731,
	}
	hash := fingerprint(video)
	if err := st.Save(row{post: video, Hash: hash, NotifiedHash: hash, Delivered: true, DetailAt: time.Unix(1797775958, 0)}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	prev, _ := json.Marshal(Status{LastOpus: video.ID, LastText: video.Summary})
	if err := os.MkdirAll(filepath.Join(dir, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "var", "status.json"), prev, 0o644); err != nil {
		t.Fatal(err)
	}
	app, err := prepare(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Store.Close()
	if !app.state.LastVideo || app.state.LastDuration != "2:25:31" {
		t.Fatalf("state %+v", app.state)
	}
	text, err := ReadStatusText(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "视频时长 2:25:31") {
		t.Fatalf("%s", text)
	}
}
