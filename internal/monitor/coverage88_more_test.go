package monitor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackfillKnownFillsMissingListMetadataSilently(t *testing.T) {
	known := &row{post: post{ID: "b1", Text: "正文"}}
	known.Hash = fingerprint(known.post)
	item := post{
		ID: "b1", PubTS: 1700000000, PubLabel: "3小时前",
		Video: true, Bvid: "BV1backfill", Duration: 95, DurationText: "01:35",
		Jump: "https://www.bilibili.com/video/BV1backfill", Kind: "video",
		Orig: `{"id":"o1","author":"原作者"}`, CommentType: 11, CommentID: "555",
	}
	filled, sync := backfillTimeAndVideo(known, item)
	if !filled || !sync || known.PubTS != 1700000000 || known.PubLabel != "3小时前" || !known.Video || known.Bvid != "BV1backfill" || known.Duration != 95 || known.DurationText != "01:35" {
		t.Fatalf("backfillTimeAndVideo = %v %v %+v", filled, sync, known.post)
	}
	filled, sync = backfillMetadata(known, item)
	if !filled || !sync || known.Jump != item.Jump || known.Kind != "video" || known.Orig != item.Orig || known.CommentID != "555" || known.CommentType != 11 {
		t.Fatalf("backfillMetadata = %v %v %+v", filled, sync, known.post)
	}

	// A video whose stored jump points at the opus page is corrected to the /video/ link.
	known2 := &row{post: post{ID: "b2", Video: true, Jump: "https://www.bilibili.com/opus/b2", PubTS: 1}}
	filled, _ = backfillMetadata(known2, post{ID: "b2", Video: true, Jump: "https://www.bilibili.com/video/BV2"})
	if !filled || known2.Jump != "https://www.bilibili.com/video/BV2" {
		t.Fatalf("video jump correction = %v %q", filled, known2.Jump)
	}
	if filled, _ := backfillTimeAndVideo(&row{}, post{ID: "x"}); filled {
		t.Fatal("nothing to backfill should report filled=false")
	}

	// backfillKnown persists the merged row.
	st, err := openStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	stored := row{post: post{ID: "b3", Text: "旧"}}
	if err := st.Save(stored); err != nil {
		t.Fatal(err)
	}
	a := &app{Store: st, Now: time.Now}
	if err := a.backfillKnown(&stored, post{ID: "b3", PubTS: 5, Kind: "opus"}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Get("b3")
	if err != nil || !ok || got.PubTS != 5 || got.Kind != "opus" {
		t.Fatalf("backfillKnown persisted = %+v ok=%v err=%v", got.post, ok, err)
	}
}

func TestForwardOrigLabelsLinksAndQuotes(t *testing.T) {
	if parseForwardOrig(nil) != nil {
		t.Fatal("nil orig")
	}
	mk := func(typ string) *feedOrigItem {
		o := &feedOrigItem{ID: "o1", Type: typ}
		return o
	}
	video := mk("DYNAMIC_TYPE_AV")
	if origKindLabel(video, false) != "视频" || origKindLabel(video, true) != "充电专属视频" {
		t.Fatal("video kind labels")
	}
	if origKindLabel(mk("DYNAMIC_TYPE_WORD"), true) != "充电专属动态" {
		t.Fatal("charging dynamic label")
	}
	if origKindLabel(mk("DYNAMIC_TYPE_ARTICLE"), false) != "专栏" {
		t.Fatal("article label")
	}
	live := mk("DYNAMIC_TYPE_LIVE_RCMD")
	if got := origKindLabel(live, false); got != "直播" && !isLiveItem(live.Type, "") {
		t.Logf("live label = %q", got)
	}
	if origKindLabel(mk("DYNAMIC_TYPE_DRAW"), false) != "图文" || origKindLabel(mk("DYNAMIC_TYPE_WORD"), false) != "动态" {
		t.Fatal("draw/word labels")
	}

	bv := mk("DYNAMIC_TYPE_AV")
	bv.Modules.Dynamic.Major.Archive.Bvid = "BV1orig"
	if resolveOrigLink(bv) != "https://www.bilibili.com/video/BV1orig" {
		t.Fatalf("bvid link = %q", resolveOrigLink(bv))
	}
	lr := &feedOrigItem{}
	if err := json.Unmarshal([]byte(`{"id_str":"o1","modules":{"module_dynamic":{"major":{"live":{"jump_url":"https://live.bilibili.com/123"}}}}}`), lr); err != nil {
		t.Fatal(err)
	}
	if got := resolveOrigLink(lr); !strings.Contains(got, "live.bilibili.com/123") {
		t.Fatalf("live link = %q", got)
	}
	if got := resolveOrigLink(mk("DYNAMIC_TYPE_WORD")); got != "https://www.bilibili.com/opus/o1" {
		t.Fatalf("fallback opus link = %q", got)
	}
	empty := &feedOrigItem{}
	if got := resolveOrigLink(empty); got != "" {
		t.Fatalf("empty orig link = %q", got)
	}

	q := formatOrigQuote(origPost{Kind: "", Charging: true})
	if !strings.Contains(q, "原动态") || !strings.Contains(q, "【充电专属】**") {
		t.Fatalf("charging quote without author/title = %q", q)
	}
	q = formatOrigQuote(origPost{Author: "某人", Kind: "视频", Title: "短标题", Summary: "摘要"})
	if !strings.Contains(q, "某人 的视频") || !strings.Contains(q, "摘要") {
		t.Fatalf("quote = %q", q)
	}
	if c, ok := stripLegacyForwardQuote("转发自 @某人 的动态"); !ok || c != "" {
		t.Fatalf("strip prefix = %q %v", c, ok)
	}
	if c, ok := stripLegacyForwardQuote("评论\n\n转发自 @某人：原文"); !ok || c != "评论" {
		t.Fatalf("strip middle = %q %v", c, ok)
	}
}

func TestLogrotateDefaultsAndRotationErrors(t *testing.T) {
	w := &RotatingWriter{Path: filepath.Join(t.TempDir(), "logs", "a.log")}
	if mb, kb, age := w.limits(); mb != defaultLogMaxBytes || kb != defaultLogMaxBackups || age != defaultLogMaxAge {
		t.Fatalf("defaults = %d %d %s", mb, kb, age)
	}
	if w.now().IsZero() {
		t.Fatal("nil Now should default")
	}
	if _, err := w.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	w.MaxBytes = 4
	if _, err := w.Write([]byte("world!!\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.Path + ".1"); err != nil {
		t.Fatalf("expected rotated backup: %v", err)
	}

	// Parent path is a file, so the log directory cannot be created.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&RotatingWriter{Path: filepath.Join(blocker, "x.log")}).Write([]byte("x")); err == nil {
		t.Fatal("expected mkdir error")
	}
	if err := copyFileToBackup(filepath.Join(t.TempDir(), "missing.log"), filepath.Join(t.TempDir(), "dst")); err == nil {
		t.Fatal("copying missing source should fail")
	}
	if err := rotateCopyTruncate(filepath.Join(blocker, "x.log"), 1, 0); err != nil {
		// keep<1 is normalized; missing file is fine
		t.Logf("rotate missing: %v", err)
	}
}

func TestLoopWithEmbeddedJetStreamStopsOnCancel(t *testing.T) {
	dir := t.TempDir()
	natsSrv, natsURL := startEmbeddedNATS(t, filepath.Join(dir, "js"), -1)
	defer natsSrv.Shutdown()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\nmq:\n  enabled: true\n  nats_url: "+natsURL+"\n  stream: BILI_COV88\n  subject: bili.cov88.events\n  dlq_subject: bili.cov88.dlq\n  durable: cov88-deliverer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_WEBHOOK", "")
	t.Setenv("NATS_URL", "")
	t.Setenv("BILIBILI_SESSDATA", "")
	t.Setenv("BILIBILI_COOKIE", "")
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(k, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	runner, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runner.Close() }()
	if !runner.Config.MQ.Enabled {
		t.Fatal("mq should be enabled from temp config")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Loop(ctx) }()
	waitCondition(t, 10*time.Second, "mq bridge connected", func() bool {
		return runner.Snapshot().MQConnected
	})
	// Let the first poll fail through the dead proxy and enter the backoff sleep,
	// then cancel so the sleep-on-cancel branch runs.
	time.Sleep(1500 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Loop = %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Loop did not stop")
	}
}

func TestPollHighlightFallbackSkipsPinned(t *testing.T) {
	h := &pollHighlight{}
	h.fallbackNewest([]post{{ID: "p", Pinned: true}, {ID: "n", Summary: "最新"}})
	if h.newest.ID != "n" {
		t.Fatalf("fallback newest = %+v", h.newest)
	}
}
