package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type countTranscript struct {
	calls int
}

func (c *countTranscript) SubmitVideoJob(_ context.Context, _ transcriptVideoJob) error {
	c.calls++
	return nil
}

func TestReadyVideoPinCheckedWhileInDetailRefreshWindow(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1798462576, 0)
	pinnedPost := post{
		ID: "1280000000000000001", Author: "史诗级韭菜", Summary: "置顶动态", Text: "置顶动态",
		PubTS: base.Add(-72 * time.Hour).Unix(), Pinned: true, Ready: true, Jump: "https://www.bilibili.com/opus/1280000000000000001",
	}
	videoPost := post{
		ID: "1286876037025628185", Author: "史诗级韭菜",
		Summary: "第1342日投资记录：市场继续疲软，阴跌回调。",
		Text:    "第1342日投资记录：市场继续疲软，阴跌回调。",
		PubTS:   base.Unix(), Video: true, Bvid: "BV1Fy2FzKEgq", Ready: true,
		Jump:        "https://www.bilibili.com/video/BV1Fy2FzKEgq",
		CommentType: 1, CommentID: "117864019265427",
	}
	pinCalls := 0
	var activePin *pinInfo
	src := &memSource{
		items: []post{pinnedPost, videoPost},
		pinFn: func(_ context.Context, commentType int, commentID string) (pinInfo, bool, error) {
			if commentType == 1 && commentID == "117864019265427" {
				pinCalls++
				if activePin != nil {
					return *activePin, true, nil
				}
			}
			return pinInfo{}, false, nil
		},
	}
	send := &memSend{}
	a := &app{
		Config: Config{
			Root: dir, Mid: 322005137, DisplayName: "呆咪",
			Interval: time.Minute, DetailRefreshCount: 3, DetailRefreshEvery: 3 * time.Minute, PinCheckCount: 8,
			Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test",
		},
		Store: st, Source: src, Send: send, Now: func() time.Time { return base },
	}
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || send.cards[0].Template != "blue" || pinCalls != 1 {
		t.Fatalf("poll 1: cards=%d pinCalls=%d", len(send.cards), pinCalls)
	}

	// 3 分钟后视频仍在 index=1 (< DetailRefreshCount=3)，UP 主置顶了一条评论，必须当轮就发现并推送。
	activePin = &pinInfo{
		RPID: "328379671680", User: "史诗级韭菜",
		Text:  "我没有真蹲坑哈，我穿着裤子的，就是没地方录视频了。",
		Likes: 219, Replies: 32, At: base.Add(27 * time.Second).Unix(),
	}
	a.Now = func() time.Time { return base.Add(3 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 2 || send.cards[1].Template != "orange" || !strings.Contains(send.cards[1].Body, "我没有真蹲坑哈") {
		t.Fatalf("poll 2 should push pin immediately while index<DetailRefreshCount: %+v", send.cards)
	}
	if !strings.Contains(send.cards[1].Quote, "**所属动态：**") || !strings.Contains(send.cards[1].Quote, "第1342日投资记录") || !strings.Contains(send.cards[1].Footer, "评论时间：") {
		t.Fatalf("pin card missing structured parent quote or comment time footer: quote=%q footer=%q", send.cards[1].Quote, send.cards[1].Footer)
	}

	// 再过 3 分钟刷新一次，既不能重复发送，也不能把库里 pin_rpid 抹空。
	a.Now = func() time.Time { return base.Add(6 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 2 {
		t.Fatalf("poll 3 duplicate send: %d", len(send.cards))
	}
	got, ok, err := st.Get(videoPost.ID)
	if err != nil || !ok || got.PinRPID != "328379671680" || got.PinNotified != "328379671680" {
		t.Fatalf("pin state lost on Ready refresh: %+v err=%v", got, err)
	}
}

func TestSyncPinPreservesDetailAt(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(1798500000, 0)
	p := post{ID: "10", Author: "史诗级韭菜", Summary: "摘要", Text: "摘要\n\n正文", PubTS: t0.Unix(), CommentType: 11, CommentID: "42"}
	if err := st.Save(row{post: p, Hash: fingerprint(p), NotifiedHash: fingerprint(p), DetailAt: t0, PinChecked: t0, Delivered: true}); err != nil {
		t.Fatal(err)
	}
	src := &memSource{
		items: []post{p},
		pinFn: func(context.Context, int, string) (pinInfo, bool, error) { return pinInfo{}, false, nil },
	}
	a := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshCount: 0, DetailRefreshEvery: 3 * time.Minute, PinCheckCount: 8, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: &memSend{}, Now: func() time.Time { return t0.Add(5 * time.Minute) },
	}
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.Get("10")
	if err != nil {
		t.Fatal(err)
	}
	if !got.DetailAt.Equal(t0) {
		t.Fatalf("syncPin should preserve DetailAt=%v, got %v", t0, got.DetailAt)
	}
	if !got.PinChecked.Equal(t0.Add(5 * time.Minute)) {
		t.Fatalf("syncPin should advance PinChecked, got %v", got.PinChecked)
	}
}

func TestNewVideoQueuedAndSubmittedOnce(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1798528398, 0)
	video := post{
		ID: "1287158740386054166", Author: "史诗级韭菜", Summary: "新视频", Text: "新视频",
		PubTS: now.Unix(), Video: true, Bvid: "BV1test123", Ready: true, Jump: "https://www.bilibili.com/video/BV1test123",
	}
	tr := &countTranscript{}
	send := &memSend{}
	a := &app{
		Config: Config{Root: dir, Mid: 322005137, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshCount: 3, DetailRefreshEvery: 3 * time.Minute, PinCheckCount: 8, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: &memSource{items: []post{video}}, Send: send, Transcript: tr, Now: func() time.Time { return now },
	}
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tr.calls != 1 {
		t.Fatalf("expected 1 transcript submit, got %d", tr.calls)
	}
	eventsBytes, err := os.ReadFile(filepath.Join(dir, "var", "events.log"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(eventsBytes), `"event":"card_queued"`); n != 1 {
		t.Fatalf("expected 1 card_queued event, got %d:\n%s", n, string(eventsBytes))
	}
}

func TestOutboxJobsNumericAndKindOrder(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p9 := post{ID: "9", Text: "older"}
	p10 := post{ID: "10", Text: "newer"}
	for _, tc := range []struct {
		kind string
		p    post
	}{
		{"pin", p10},
		{"edit", p9},
		{"new", p9},
		{"pin", p9},
		{"new", p10},
	} {
		if err := st.Enqueue(tc.kind, tc.p, post{}); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := st.Jobs()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"9:new", "9:edit", "9:pin", "10:new", "10:pin"}
	if len(jobs) != len(want) {
		t.Fatalf("jobs len %d", len(jobs))
	}
	for i, w := range want {
		got := jobs[i].Current.ID + ":" + jobs[i].Kind
		if got != w {
			t.Fatalf("job[%d] = %s, want %s", i, got, w)
		}
	}
}
