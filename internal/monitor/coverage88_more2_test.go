package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuthFallbackNilReceiverAndErrorClassification(t *testing.T) {
	var m *authFallbackManager
	if m.now().IsZero() {
		t.Fatal("nil manager now")
	}
	m.SetMetrics(nil)
	m.SetRefresher(nil)
	m.MaybeCheckHealth(context.Background())
	if m.Status() != SessDataStatusUnconfigured {
		t.Fatal("nil manager status")
	}
	if m.ShouldTrigger(0, time.Time{}) {
		t.Fatal("nil manager must not trigger fallback")
	}
	if items, outcome, err := m.TryList(context.Background(), 1); items != nil || outcome != "unconfigured" || err != nil {
		t.Fatalf("nil TryList = %v %q %v", items, outcome, err)
	}

	unconfigured := newAuthFallbackManager(nil, nil, nil, nil)
	if unconfigured.ShouldTrigger(0, time.Time{}) {
		t.Fatal("unconfigured fallback must not trigger")
	}
	if _, outcome, _ := unconfigured.TryList(context.Background(), 1); outcome != "unconfigured" {
		t.Fatalf("unconfigured TryList outcome = %q", outcome)
	}
	unconfigured.MaybeCheckHealth(context.Background())
	if unconfigured.Status() != SessDataStatusUnconfigured {
		t.Fatal("health check without cookie should stay unconfigured")
	}

	if isAuthRiskError(errors.New("plain")) {
		t.Fatal("non-bili error is not risk")
	}
	if !isAuthRiskError(&biliError{Code: 412}) || isAuthRiskError(&biliError{Code: -404}) {
		t.Fatal("risk classification mismatch")
	}
}

func TestLoadConfigRejectsInvalidFiles(t *testing.T) {
	t.Setenv("FEISHU_WEBHOOK", "")
	for name, body := range map[string]string{
		"bad_yaml":    "bilibili: [\n",
		"missing_mid": "bilibili:\n  interval_seconds: 60\n",
		"bad_mode":    "bilibili:\n  mid: 1\nnotification:\n  mode: email\n",
		"bad_timeout": "bilibili:\n  mid: 1\ntranscript:\n  enabled: true\n  timeout_seconds: -3\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(dir); err == nil {
			t.Errorf("%s: expected LoadConfig error", name)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_WEBHOOK", "https://example.com/not-feishu")
	if _, err := LoadConfig(dir); err == nil || !strings.Contains(err.Error(), "Webhook") {
		t.Fatalf("invalid webhook = %v", err)
	}
	t.Setenv("FEISHU_WEBHOOK", "")
	t.Setenv("BILIBILI_REFRESH_TOKEN", "refresh-from-env")
	if got := loadBiliRefreshToken(); got != "refresh-from-env" {
		t.Fatalf("refresh token = %q", got)
	}
	t.Setenv("BILIBILI_REFRESH_TOKEN", "")
	t.Setenv("BILIBILI_AC_TIME_VALUE", "ac-time")
	if got := loadBiliRefreshToken(); got != "ac-time" {
		t.Fatalf("ac_time fallback = %q", got)
	}

	envDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(envDir, ".env"), []byte("# comment\nno-equals-line\nCOV88_NEW_KEY=\"quoted\"\nCOV88_EXISTING=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COV88_EXISTING", "from-env")
	LoadEnv(envDir)
	if os.Getenv("COV88_NEW_KEY") != "quoted" || os.Getenv("COV88_EXISTING") != "from-env" {
		t.Fatalf("LoadEnv: new=%q existing=%q", os.Getenv("COV88_NEW_KEY"), os.Getenv("COV88_EXISTING"))
	}
	_ = os.Unsetenv("COV88_NEW_KEY")
}

func TestParseHelpersFlexibleFieldsAndParagraphs(t *testing.T) {
	if blockedHint(&blockedInfo{Title: "充电专属", HintMessage: "充电专属视频，开通后观看"}) != "充电专属视频，开通后观看" {
		t.Fatal("hint containing title should be used alone")
	}
	if blockedHint(&blockedInfo{Title: "标题", HintMessage: "提示"}) != "标题\n提示" {
		t.Fatal("title+hint join")
	}
	if blockedHint(&blockedInfo{HintMessage: "只有提示"}) != "只有提示" || blockedHint(nil) != "" {
		t.Fatal("hint only / nil")
	}
	if a, b, c := parseLiveRcmd(""); a != "" || b != "" || c != "" {
		t.Fatal("empty live rcmd")
	}
	if a, _, _ := parseLiveRcmd("{bad"); a != "" {
		t.Fatal("bad live rcmd json")
	}
	if title, cover, jump := parseLiveRcmd(`{"live_play_info":{"title":" 直播 ","cover":"c","link":"l"}}`); title != "直播" || cover != "c" || jump != "l" {
		t.Fatalf("live rcmd = %q %q %q", title, cover, jump)
	}

	var d flexDuration
	for _, raw := range []string{``, `null`, `""`, `"1:02:03"`, `90`, `"45"`} {
		if err := d.UnmarshalJSON([]byte(raw)); err != nil {
			t.Errorf("flexDuration %q: %v", raw, err)
		}
	}
	if d != 45 {
		t.Fatalf("flexDuration = %d", d)
	}
	if err := d.UnmarshalJSON([]byte(`"1:xx"`)); err == nil {
		t.Fatal("bad clock duration should fail")
	}
	if err := d.UnmarshalJSON([]byte(`"\x"`)); err == nil {
		t.Fatal("bad string escape should fail")
	}
	if err := d.UnmarshalJSON([]byte(`{}`)); err == nil {
		t.Fatal("object duration should fail")
	}

	var f flexInt64
	for _, raw := range []string{``, `null`, `""`, `"123"`, `456`} {
		if err := f.UnmarshalJSON([]byte(raw)); err != nil {
			t.Errorf("flexInt64 %q: %v", raw, err)
		}
	}
	if f != 456 {
		t.Fatalf("flexInt64 = %d", f)
	}
	if f.UnmarshalJSON([]byte(`"abc"`)) == nil || f.UnmarshalJSON([]byte(`"\x"`)) == nil || f.UnmarshalJSON([]byte(`{}`)) == nil {
		t.Fatal("invalid flexInt64 should fail")
	}

	var para detailParagraph
	if err := json.Unmarshal([]byte(`{"list":{"items":[{"nodes":[{"word":{"words":"第一项"}}]},{"nodes":[{"rich":{"orig_text":"@某人"}},{"rich":{"text":"#话题#"}},{}]}]}}`), &para); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	writeParagraphText(&sb, para)
	if got := sb.String(); !strings.Contains(got, "第一项\n@某人#话题#") {
		t.Fatalf("list paragraph text = %q", got)
	}

	imgs := appendParagraphImages(nil, json.RawMessage(`null`), json.RawMessage(`[{"img_src":"https://i0.hdslb.com/a.jpg?x=1"}]`), json.RawMessage(`{"pics":[{"src":"https://i0.hdslb.com/b.jpg"}]}`))
	if len(imgs) != 2 {
		t.Fatalf("paragraph images = %v", imgs)
	}
	if got := normalizeImageURL("https://i0.hdslb.com/a.jpg?x=1"); strings.Contains(got, "?") {
		t.Fatalf("normalizeImageURL = %q", got)
	}
}
