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

func TestCLI_ParseCatchupCheckConfigStatusAndCatchupItem(t *testing.T) {
	limit, force, err := ParseCatchup([]string{"--limit", "10", "--force"})
	if err != nil || limit != 10 || !force {
		t.Fatalf("ParseCatchup got (%d,%v,%v)", limit, force, err)
	}
	for _, bad := range [][]string{{"--limit"}, {"--limit", "0"}, {"--limit", "abc"}, {"--unknown"}} {
		if _, _, err := ParseCatchup(bad); err == nil {
			t.Errorf("ParseCatchup(%v) expected error", bad)
		}
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_WEBHOOK", "")
	if err := CheckConfig(context.Background(), dir, false); err != nil {
		t.Fatalf("CheckConfig(no webhook): %v", err)
	}
	if err := TestNotification(context.Background(), dir); err == nil {
		t.Fatal("expected TestNotification error when webhook empty")
	}
	t.Setenv("FEISHU_WEBHOOK", "https://open.feishu.cn/open-apis/bot/v2/"+"hook/test-check-cfg")
	t.Setenv("FEISHU_APP_ID", "cli_test")
	t.Setenv("FEISHU_APP_SECRET", "sec_test")
	if err := CheckConfig(context.Background(), dir, false); err != nil {
		t.Fatalf("CheckConfig(with webhook+app): %v", err)
	}

	if _, err := ReadStatusText(dir); err == nil {
		t.Fatal("expected ReadStatusText error when status.json missing")
	}
	if _, err := ReadStatus(dir); err == nil {
		t.Fatal("expected ReadStatus error when status.json missing")
	}
	if err := os.MkdirAll(filepath.Join(dir, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	stBytes, _ := json.Marshal(Status{
		Running:         true,
		PID:             1234,
		Tracked:         5,
		Webhook:         true,
		ImageUpload:     true,
		Interval:        60,
		LastListOK:      now,
		NextPollAt:      now.Add(time.Minute),
		UpdatedAt:       now,
		LastDuration:    "02:30",
		EmptyListStreak: 1,
		EmptyListSince:  now,
	})
	if err := os.WriteFile(filepath.Join(dir, "var", "status.json"), stBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	txt, err := ReadStatusText(dir)
	if err != nil || !strings.Contains(txt, "跟踪：5") {
		t.Fatalf("ReadStatusText: %q err=%v", txt, err)
	}
	if err := serviceHealth(dir); err != nil {
		t.Fatalf("serviceHealth: %v", err)
	}

	// catchupItem: new -> already notified skipped -> edit -> force
	st, err := openStore(filepath.Join(dir, "var", "catchup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	src := &catchupStubSource{
		details: map[string]post{
			"c1": {ID: "c1", Author: "UP", Text: "hello world", PubTS: now.Unix()},
		},
	}
	a := &app{
		Config: Config{Root: dir, Mid: 123, Interval: time.Minute},
		Source: src,
		Store:  st,
		Now:    func() time.Time { return now },
	}
	queued, err := catchupItem(context.Background(), a, post{ID: "c1", Jump: "https://b23.tv/c1", Video: true, Duration: 90, Bvid: "BV1test"}, false)
	if err != nil || !queued {
		t.Fatalf("catchupItem new: queued=%v err=%v", queued, err)
	}
	// Mark notified with same hash -> skip without force
	saved, ok, _ := st.Get("c1")
	if !ok {
		t.Fatal("expected saved row")
	}
	saved.NotifiedHash = saved.Hash
	_ = st.Save(saved)
	queued, err = catchupItem(context.Background(), a, post{ID: "c1", Jump: "https://b23.tv/c1", Video: true, Duration: 90, Bvid: "BV1test"}, false)
	if err != nil || queued {
		t.Fatalf("catchupItem already notified should skip: queued=%v err=%v", queued, err)
	}
	// Force requeue
	queued, err = catchupItem(context.Background(), a, post{ID: "c1", Jump: "https://b23.tv/c1", Video: true, Duration: 90, Bvid: "BV1test"}, true)
	if err != nil || !queued {
		t.Fatalf("catchupItem force: queued=%v err=%v", queued, err)
	}
	// Edit detection
	src.details["c1"] = post{ID: "c1", Author: "UP", Text: "edited text", PubTS: now.Unix()}
	queued, err = catchupItem(context.Background(), a, post{ID: "c1"}, false)
	if err != nil || !queued {
		t.Fatalf("catchupItem edit: queued=%v err=%v", queued, err)
	}
}

func TestHelpers_ChargingPinNodesKindsLockRotateAndLoop(t *testing.T) {
	if !isChargingSignal(true, "", "", "", nil) ||
		!isChargingSignal(false, "", "MAJOR_TYPE_BLOCKED", "", nil) ||
		!isChargingSignal(false, "充电专属", "", "", nil) ||
		!isChargingSignal(false, "", "", "充电专属", nil) ||
		!isChargingSignal(false, "", "", "", &blockedInfo{BlockedType: 1}) ||
		!isChargingSignal(false, "", "", "", &blockedInfo{Title: "充电解锁"}) ||
		isChargingSignal(false, "", "", "", nil) {
		t.Fatal("isChargingSignal mismatch")
	}

	validPin := []byte(`{"code":0,"data":{"top":{"upper":{"rpid_str":"999","like":5,"ctime":1700000000,"content":{"message":"置顶消息"}}}}} `)
	if info, ok, err := parsePinResponse(validPin); err != nil || !ok || info.RPID != "999" || info.Text != "置顶消息" {
		t.Fatalf("parsePinResponse valid: (%+v,%v,%v)", info, ok, err)
	}
	if _, ok, err := parsePinResponse([]byte(`{"code":0,"data":{"top":{}}}`)); err != nil || ok {
		t.Fatalf("parsePinResponse empty: ok=%v err=%v", ok, err)
	}
	if _, _, err := parsePinResponse([]byte("{bad")); err == nil {
		t.Fatal("expected parse error")
	}

	for _, tc := range []struct {
		p    post
		want string
	}{
		{post{Kind: postKindForward}, "forward"},
		{post{Kind: "video"}, "video"},
		{post{Kind: "article"}, "article"},
		{post{Kind: "live"}, "live"},
		{post{Kind: "opus"}, "opus"},
		{post{Video: true}, "video"},
		{post{Kind: "custom"}, "other"},
		{post{}, "opus"},
	} {
		if got := normalizePostKind(tc.p); got != tc.want {
			t.Errorf("normalizePostKind(%+v) = %q, want %q", tc.p, got, tc.want)
		}
	}

	if (Config{DisplayName: "A"}).Name("B") != "A" || (Config{}).Name("B") != "B" || (Config{}).Name("") != "博主" {
		t.Fatal("Config.Name mismatch")
	}
	if _, err := parseCatchupSince("2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := parseCatchupSince("not-a-date"); err == nil {
		t.Fatal("expected error for invalid catchup_since")
	}
	envDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(envDir, ".env"), []byte("A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkEnvPerm(envDir); err == nil {
		t.Fatal("expected 0644 .env perm error")
	}

	lockDir := t.TempDir()
	l1, err := AcquireInstanceLock(lockDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireInstanceLock(lockDir); err == nil {
		t.Fatal("second AcquireInstanceLock should fail")
	}
	if err := l1.Close(); err != nil {
		t.Fatal(err)
	}
	var nilLock *InstanceLock
	if err := nilLock.Close(); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := withSendLock(t.TempDir(), func() error { called = true; return nil }); err != nil || !called {
		t.Fatalf("withSendLock failed: called=%v err=%v", called, err)
	}

	rw := NewRotatingWriter(filepath.Join(t.TempDir(), "test.log"))
	if _, err := rw.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if err := rw.Rotate(); err != nil {
		t.Fatal(err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}

	if panicString(errors.New("boom")) != "boom" || panicString("str") != "str" || panicString(42) == "" {
		t.Fatal("panicString mismatch")
	}
	sanitized := sanitizeDetails(map[string]any{"err": "SESSDATA=xyz123", "n": 1, "e": errors.New("SESSDATA=abc")}).(map[string]any)
	if strings.Contains(sanitized["err"].(string), "xyz123") {
		t.Fatalf("sanitizeDetails leaked: %v", sanitized)
	}
	if resolveAuthorName("u1", "u2") != "u1" || resolveAuthorName("", "u2") != "u2" {
		t.Fatal("resolveAuthorName mismatch")
	}
	if !strings.Contains(formatPinParentHeadline(post{Charging: true}, "My Title"), "充电专属") ||
		!strings.Contains(formatPinParentHeadline(post{Charging: true}, ""), "充电专属") ||
		formatPinParentHeadline(post{}, "") != "" ||
		formatPinParentHeadline(post{}, "Normal") == "" {
		t.Fatal("formatPinParentHeadline mismatch")
	}
	if imageFilename([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}, "image/png") == "" || imageFilename([]byte("hello"), "image/jpeg") == "" {
		t.Fatal("imageFilename mismatch")
	}

	// recoverOutboxOnStart & Runner lifecycle (Loop cancel + MarkStopped + randUnit + pause)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runner.Close() }()
	oldTS := time.Now().Add(-10 * time.Minute)
	if err := runner.Store.EnqueueOutbox("new", post{ID: "stale-1", Kind: "opus"}, post{}, oldTS, 5); err != nil {
		t.Fatal(err)
	}
	_, _ = runner.Store.db.Exec("UPDATE outbox_events SET status = 'delivering', updated_at = ? WHERE event_key = 'stale-1:new'", oldTS.Unix())
	runner.recoverOutboxOnStart()
	pending, _, _, _ := runner.Store.OutboxCounts()
	if pending != 1 {
		t.Fatalf("expected stale delivering row recovered to pending, got pending=%d", pending)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runner.Loop(ctx); err != nil {
		t.Fatalf("Loop with cancelled ctx: %v", err)
	}
	runner.MarkStopped()
	if runner.Snapshot().Running {
		t.Fatal("expected Running=false after MarkStopped")
	}
	if u := runner.randUnit(); u < 0 || u >= 1 {
		t.Fatalf("randUnit out of [0,1): %v", u)
	}

	dst := post{ID: "1"}
	mergeCatchupListFields(&dst, post{ID: "1", Author: "UP", PubTS: 100, Video: true, Duration: 60, Bvid: "BV1x", Jump: "https://b23.tv/1"})
	if !dst.Video || dst.Duration != 60 || dst.Bvid != "BV1x" || dst.Jump != "https://b23.tv/1" {
		t.Fatalf("mergeCatchupListFields failed: %+v", dst)
	}
}

type catchupStubSource struct {
	details map[string]post
}

func (s *catchupStubSource) List(context.Context, int64) ([]post, error) { return nil, nil }
func (s *catchupStubSource) Detail(_ context.Context, id string) (post, error) {
	return s.details[id], nil
}

func (s *catchupStubSource) Pin(context.Context, int, string) (pinInfo, bool, error) {
	return pinInfo{}, false, nil
}

func TestHelpers_AdditionalCoverage(t *testing.T) {
	if got, _ := stripLegacyForwardQuote("评论\n\n> 原动态\n> 第二行"); !strings.Contains(got, "评论") {
		t.Fatalf("stripLegacyForwardQuote: %q", got)
	}
	if got, _ := stripLegacyForwardQuote("纯文本"); got != "纯文本" {
		t.Fatalf("stripLegacyForwardQuote plain: %q", got)
	}

	if w, h := webpSize([]byte("short")); w != 0 || h != 0 {
		t.Fatal("expected short webp 0,0")
	}
	if w, h := webpSize(make([]byte, 32)); w != 0 || h != 0 {
		t.Fatal("expected non-RIFF 0,0")
	}
	vp8x := make([]byte, 30)
	copy(vp8x[0:4], "RIFF")
	copy(vp8x[8:12], "WEBP")
	copy(vp8x[12:16], "VP8X")
	vp8x[24] = 99
	vp8x[27] = 49
	if w, h := webpSize(vp8x); w != 100 || h != 50 {
		t.Fatalf("webpSize VP8X: (%d,%d)", w, h)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	WatchLogs(ctx, t.TempDir())

	if _, err := spaceFeedItemCount([]byte("{bad")); err == nil {
		t.Fatal("expected spaceFeedItemCount error on bad JSON")
	}
	if n, err := spaceFeedItemCount([]byte(`{"data":{"items":[{},{}]}}`)); err != nil || n != 2 {
		t.Fatalf("spaceFeedItemCount: n=%d err=%v", n, err)
	}

	logClose(errors.New("close err"))
	logClose(nil)
}
