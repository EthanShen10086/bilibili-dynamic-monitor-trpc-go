package monitor

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type countingMemSource struct {
	*memSource
	detailCalls atomic.Int32
}

func (c *countingMemSource) List(ctx context.Context, mid int64) ([]post, error) {
	return c.memSource.List(ctx, mid)
}

func (c *countingMemSource) Detail(ctx context.Context, id string) (post, error) {
	c.detailCalls.Add(1)
	return c.memSource.Detail(ctx, id)
}

func (c *countingMemSource) Pin(ctx context.Context, typ int, id string) (pinInfo, bool, error) {
	return c.memSource.Pin(ctx, typ, id)
}

func TestRelativePubLabelChangeDoesNotEnqueueEdit(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	stored := post{
		ID:       "1283927035171831824",
		Summary:  "【直播回放】每周聊聊天 2026年12月20日19点场",
		Text:     "【直播回放】每周聊聊天 2026年12月20日19点场",
		PubTS:    1797775958,
		PubLabel: "1小时前",
		Video:    true,
		Duration: 8731,
		Jump:     "https://www.bilibili.com/video/BVtest",
		Images:   []string{"https://i0.hdslb.com/bfs/archive/cover.jpg"},
		Ready:    true,
	}
	legacyHash := "d3e88c07b67def8809a1726aee3c79abe06e153d47ab4b65d05c965f01f14676"
	if err := st.Save(row{post: stored, Hash: legacyHash, NotifiedHash: legacyHash, Delivered: true, DetailAt: time.Unix(1797775958, 0)}); err != nil {
		t.Fatal(err)
	}
	listed := stored
	listed.PubLabel = "2小时前"
	base := &memSource{items: []post{listed}, details: map[string]post{"1283927035171831824": listed}}
	src := &countingMemSource{memSource: base}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797777000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if src.detailCalls.Load() != 0 {
		t.Fatalf("detail calls %d", src.detailCalls.Load())
	}
	if len(send.cards) != 0 {
		t.Fatalf("unexpected send %+v", send.cards)
	}
	got, ok, err := st.Get(stored.ID)
	if err != nil || !ok || got.PubLabel != "2小时前" {
		t.Fatalf("label not refreshed: %v %+v", err, got)
	}
	wantHash := fingerprint(post{Text: stored.Text, PubTS: stored.PubTS, Images: stored.Images})
	if got.Hash != wantHash {
		t.Fatalf("hash not migrated: got %s want %s", got.Hash, wantHash)
	}
	if got.NotifiedHash != legacyHash {
		t.Fatalf("notified hash should stay legacy until real edit: %s", got.NotifiedHash)
	}
}

func TestPubLabelOnlySkipsDetailWhenStoredDetailRicherThanList(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	stored := post{
		ID:       "99",
		Summary:  "标题",
		Text:     "标题\n\n详情里很长的一段正文",
		PubTS:    1797732000,
		PubLabel: "1小时前",
		Jump:     "https://www.bilibili.com/opus/99",
		Images: []string{
			"https://i0.hdslb.com/bfs/new_dyn/a.jpg",
			"https://i0.hdslb.com/bfs/new_dyn/b.jpg",
			"https://i0.hdslb.com/bfs/new_dyn/c.jpg",
		},
	}
	legacyHash := "d3e88c07b67def8809a1726aee3c79abe06e153d47ab4b65d05c965f01f14676"
	if err := st.Save(row{post: stored, Hash: legacyHash, NotifiedHash: legacyHash, Delivered: true, DetailAt: time.Unix(1797732000, 0)}); err != nil {
		t.Fatal(err)
	}
	listed := post{
		ID:       "99",
		Summary:  "标题",
		Text:     "标题",
		PubTS:    1797732000,
		PubLabel: "2小时前",
		Jump:     stored.Jump,
		Images:   []string{"https://i0.hdslb.com/bfs/new_dyn/a.jpg"},
	}
	base := &memSource{items: []post{listed}, details: map[string]post{"99": stored}}
	src := &countingMemSource{memSource: base}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if src.detailCalls.Load() != 0 {
		t.Fatalf("detail calls %d", src.detailCalls.Load())
	}
	if len(send.cards) != 0 {
		t.Fatalf("unexpected send %+v", send.cards)
	}
}

func TestBodyChangeStillEnqueuesEdit(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	stored := post{ID: "3", Summary: "标题", Text: "标题\n\n旧正文", PubTS: 1797732000, PubLabel: "1小时前", Jump: "https://www.bilibili.com/opus/3"}
	h := fingerprint(stored)
	if err := st.Save(row{post: stored, Hash: h, NotifiedHash: h, Delivered: true, DetailAt: time.Unix(0, 0)}); err != nil {
		t.Fatal(err)
	}
	listed := post{ID: "3", Summary: "标题", Text: "标题", PubTS: 1797732000, PubLabel: "2小时前", Jump: stored.Jump}
	updated := stored
	updated.Text = "标题\n\n新正文"
	updated.PubLabel = "2小时前"
	base := &memSource{items: []post{listed}, details: map[string]post{"3": updated}}
	src := &countingMemSource{memSource: base}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshCount: 3, DetailRefreshEvery: time.Minute, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if src.detailCalls.Load() != 1 {
		t.Fatalf("detail calls %d", src.detailCalls.Load())
	}
	if len(send.cards) != 1 {
		t.Fatalf("expected edit card, got %+v", send.cards)
	}
}
