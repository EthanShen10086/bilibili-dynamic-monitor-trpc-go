package monitor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSpaceFeedKeepsPinnedPost(t *testing.T) {
	body := []byte(`{"data":{"items":[
	  {"id_str":"1186979912379006998","modules":{"module_tag":{"text":"置顶"},"module_dynamic":{"major":{"opus":{"title":"最终的投资","jump_url":"//www.bilibili.com/opus/1186979912379006998"}}}}},
	  {"id_str":"1282277767719682088","modules":{"module_dynamic":{"desc":{"text":"国家队这几天在保科技"},"major":{"opus":{"jump_url":"//www.bilibili.com/opus/1282277767719682088"}}}}}
	]}}`)
	posts, err := parseSpaceFeed(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 || !posts[0].Pinned || posts[0].Summary != "最终的投资" {
		t.Fatalf("%+v", posts)
	}
	if posts[0].Link() != "https://www.bilibili.com/opus/1186979912379006998" {
		t.Fatal(posts[0].Link())
	}
	if posts[1].Pinned || posts[1].Summary != "国家队这几天在保科技" {
		t.Fatalf("%+v", posts[1])
	}
	timed := []byte(`{"data":{"items":[{"id_str":"3","modules":{"module_author":{"name":"史诗级韭菜","pub_time":"2026年12月16日 11:32","pub_ts":1797391958},"module_dynamic":{"major":{"opus":{"title":"国家队这几天在保科技","summary":{"text":"科技板块ETF有不少放量信号"}}}}}}]}}`)
	full, err := parseSpaceFeed(timed)
	if err != nil || full[0].PubTS != 1797391958 || !strings.Contains(full[0].Text, "科技板块ETF") || !strings.HasPrefix(full[0].Text, "国家队") {
		t.Fatalf("%v %+v", err, full)
	}
	card := buildCard("呆咪", true, full[0], post{})
	if !strings.Contains(card.Body, "**国家队这几天在保科技**") || !strings.Contains(card.Footer, "2026-12-16 11:32") {
		t.Fatalf("card %s", card.Body)
	}
	video := []byte(`{"data":{"items":[{"id_str":"9","type":"DYNAMIC_TYPE_AV","basic":{"comment_type":1,"comment_id_str":"55"},"modules":{"module_author":{"pub_ts":1797328440},"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{"title":"一条视频","desc":"简介","cover":"https://i0.hdslb.com/a.jpg","duration":1821,"bvid":"BV1xx"}}}}}]}}`)
	got, err := parseSpaceFeed(video)
	if err != nil || !got[0].Ready || !got[0].Video || got[0].Duration != 1821 || got[0].Link() != "https://www.bilibili.com/video/BV1xx" {
		t.Fatalf("%v %+v", err, got)
	}
	shown := buildCard("呆咪", true, got[0], post{})
	if !strings.Contains(shown.Title, "发布了新视频") || shown.Button != "点击观看" || !shown.Primary || !strings.Contains(shown.Footer, "视频时长：30:21") || shown.Images[0] != "https://i0.hdslb.com/a.jpg" {
		t.Fatalf("%+v", shown)
	}
}

func TestAgedPinnedPostIsNotAnnouncedAsNew(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	pinned := post{ID: "118", Summary: "最终的投资", Text: "最终的投资\n\n正文", Pinned: true, PubTS: 1700000000}
	src := &memSource{items: []post{pinned}, details: map[string]post{"118": pinned}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797400000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 0 {
		t.Fatalf("aged pin announced: %+v", send.cards)
	}
}

func TestMixinKey(t *testing.T) {
	got := mixinKey("7cd084941338484aae1ad9425b84077c", "4932caff0ff746eab6f01bf08b70ac45")
	if got != "ea1db124af3c7062474693fa704f4ff8" {
		t.Fatalf("mixin %s", got)
	}
}

func TestEditCardMatchesObservedPost(t *testing.T) {
	previous := post{ID: "1280062921832923142", Text: "现在市场对物业股的态度\n\n类似于女儿本身很聪明很漂亮，也没什么坏事的本人的记录 ，但是家族名声臭名昭著，导致嫁不出去，要嫁只能嫁个老汉"}
	current := previous
	current.Text = "现在市场对物业股的态度\n\n类似于女儿本身很聪明很漂亮，也没什么坏事的本人的记录 ，但是家族名声臭名昭著，过去1-2个月内更是涌现出新世界发展、华发、华润置地一门三豪杰的壮举，导致彻底嫁不出去了，要嫁只能嫁个老汉"
	current.PubTS = 1796876274
	current.Images = []string{"https://i0.hdslb.com/bfs/new_dyn/example.png"}
	got := buildCard("呆咪", false, current, previous)
	if got.Template != "yellow" || !strings.Contains(got.Title, "呆咪 编辑了动态") {
		t.Fatalf("header %+v", got)
	}
	if !strings.Contains(got.Body, "<font color='green'>过去1-2个月内更是涌现出新世界发展、华发、华润置地一门三豪杰的壮举，导致彻底嫁不出去了") {
		t.Fatalf("missing insertion: %s", got.Body)
	}
	if !strings.Contains(got.Body, "<font color='red'>导致嫁不出去") {
		t.Fatalf("missing deletion: %s", got.Body)
	}
	if !strings.Contains(got.Footer, "2026-12-10 12:17") {
		t.Fatalf("time: %s", got.Body)
	}
}

func TestExtractsThreeImagesFromOpus(t *testing.T) {
	feed := []byte(`{"data":{"items":[{"id_str":"1283000000000000001","modules":{"module_author":{"name":"史诗级韭菜","pub_time":"2026年12月20日 10:00","pub_ts":1797732000},"module_dynamic":{"major":{"opus":{"title":"事件驱动毁灭之年","jump_url":"//www.bilibili.com/opus/1283000000000000001","summary":{"text":"三张配图都要出现在卡片里"},"pics":[{"url":"http://i0.hdslb.com/bfs/new_dyn/a.jpg@672w.webp"},{"src":"//i0.hdslb.com/bfs/new_dyn/b.png"},{"url":"https://i0.hdslb.com/bfs/new_dyn/c.jpg"}]}}}}}]}}`)
	posts, err := parseSpaceFeed(feed)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || len(posts[0].Images) != 3 {
		t.Fatalf("feed images %+v", posts)
	}
	if posts[0].Images[0] != "https://i0.hdslb.com/bfs/new_dyn/a.jpg" || posts[0].Images[1] != "https://i0.hdslb.com/bfs/new_dyn/b.png" {
		t.Fatalf("normalized %+v", posts[0].Images)
	}
	if posts[0].Link() != "https://www.bilibili.com/opus/1283000000000000001" {
		t.Fatal(posts[0].Link())
	}
	detail := []byte(`{"data":{"item":{"id_str":"1283000000000000001","basic":{"jump_url":"https://www.bilibili.com/opus/1283000000000000001"},"modules":[
	  {"module_top":{"display":{"album":{"pics":[{"url":"https://i0.hdslb.com/bfs/new_dyn/a.jpg"}]}}}},
	  {"module_title":{"text":"事件驱动毁灭之年"}},
	  {"module_author":{"name":"史诗级韭菜","pub_time":"2026年12月20日 10:00","pub_ts":1797732000}},
	  {"module_content":{"paragraphs":[
	    {"text":{"nodes":[{"word":{"words":"三张配图都要出现在卡片里"}}]}},
	    {"pic":{"pics":[{"url":"https://i0.hdslb.com/bfs/new_dyn/a.jpg"},{"url":"https://i0.hdslb.com/bfs/new_dyn/b.png"}]}},
	    {"pics":{"pics":[{"url":"https://i0.hdslb.com/bfs/new_dyn/c.jpg"}]}}
	  ]}}
	]}}}`)
	got, err := parseDetail(detail)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 3 || !strings.Contains(got.Text, "事件驱动毁灭之年") {
		t.Fatalf("%+v", got)
	}
	card := buildCard("呆咪", true, got, post{})
	if card.Template != "green" || card.Title != "📢 呆咪 发布了新动态" || card.Button != "查看当前动态" || len(card.Images) != 3 {
		t.Fatalf("%+v", card)
	}
	if !strings.Contains(card.Body, "**事件驱动毁灭之年**") || !strings.Contains(card.Footer, "🕐 ") {
		t.Fatalf("card body/footer %+v", card)
	}
}

func TestParseDetail(t *testing.T) {
	body := []byte(`{"data":{"item":{"id_str":"1280062921832923142","modules":[
	  {"module_top":{"display":{"album":{"pics":[{"url":"http://i0.hdslb.com/bfs/a.png"}]}}}},
	  {"module_author":{"name":"史诗级韭菜","pub_time":"编辑于 2026年12月10日 12:22","pub_ts":"1796876274"}},
	  {"module_content":{"paragraphs":[{"text":{"nodes":[{"word":{"words":"现在市场对物业股的态度\n\n正文"}}]}}]}}
	]}}}`)
	got, err := parseDetail(body)
	if err != nil {
		t.Fatal(err)
	}
	if got.Author != "史诗级韭菜" || got.PubTS != 1796876274 || got.Images[0] != "https://i0.hdslb.com/bfs/a.png" {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got.Text, "正文") {
		t.Fatal(got.Text)
	}
}

type memSource struct {
	items   []post
	details map[string]post
	pinFn   func(context.Context, int, string) (pinInfo, bool, error)
}

func (m *memSource) List(context.Context, int64) ([]post, error) { return m.items, nil }
func (m *memSource) Detail(_ context.Context, id string) (post, error) {
	return m.details[id], nil
}
func (m *memSource) Pin(ctx context.Context, typ int, id string) (pinInfo, bool, error) {
	if m.pinFn != nil {
		return m.pinFn(ctx, typ, id)
	}
	return pinInfo{}, false, nil
}

type memSend struct{ cards []card }

func (m *memSend) Send(_ context.Context, c card) error {
	m.cards = append(m.cards, c)
	return nil
}

func TestBaselineThenEditAndNew(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "var", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	original := post{ID: "1", Author: "史诗级韭菜", Summary: "标题", Text: "标题\n\n原文导致嫁不出去", PubTS: 1796876274}
	src := &memSource{items: []post{original}, details: map[string]post{"1": original}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshCount: 3, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test", SQLitePath: filepath.Join(dir, "var", "state.db")},
		Store:  st,
		Source: src,
		Send:   send,
		Now:    func() time.Time { return time.Unix(1700000000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 0 {
		t.Fatalf("baseline sent %+v", send.cards)
	}
	edited := original
	edited.Text = "标题\n\n原文彻底嫁不出去了"
	edited.Summary = "标题\n\n原文彻底嫁不出去了"
	src.details["1"] = edited
	src.items[0] = edited
	app.Now = func() time.Time { return time.Unix(1700001000, 0) }
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || !strings.Contains(send.cards[0].Title, "编辑了动态") {
		t.Fatalf("edit cards %+v", send.cards)
	}
	fresh := post{ID: "2", Author: "史诗级韭菜", Summary: "新的一条", Text: "新的一条\n\n内容", PubTS: 1797000000}
	src.items = []post{fresh, edited}
	src.details["2"] = fresh
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 2 || !strings.Contains(send.cards[1].Title, "发布了新动态") {
		t.Fatalf("new cards %+v", send.cards)
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 2 {
		t.Fatalf("duplicate send %d", len(send.cards))
	}
}

func TestPinnedComment(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	original := post{ID: "1", Author: "史诗级韭菜", Summary: "标题", Text: "标题\n\n正文", CommentType: 11, CommentID: "99"}
	src := &memSource{items: []post{original}, details: map[string]post{"1": original}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Minute, PinCheckCount: 8, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1700000000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	pinned := original
	src.details["1"] = pinned
	src.pinFn = func(context.Context, int, string) (pinInfo, bool, error) {
		return pinInfo{RPID: "7", User: "lota", Text: "客观存在的理由和证据是什么？", Likes: 10, Replies: 12, At: 1796700000}, true, nil
	}
	app.Now = func() time.Time { return time.Unix(1700002000, 0) }
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || !strings.Contains(send.cards[0].Title, "新置顶评论") || !strings.Contains(send.cards[0].Body, "lota") || send.cards[0].Button != "查看当前动态" || send.cards[0].Link == "" {
		t.Fatalf("%+v", send.cards)
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 {
		t.Fatalf("duplicate pin %d", len(send.cards))
	}
}

func TestCardPayloadEmbedsPreviewImages(t *testing.T) {
	var uploaded int
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-test","expire":7200}`))
	})
	mux.HandleFunc("/open-apis/im/v1/images", func(w http.ResponseWriter, r *http.Request) {
		uploaded++
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("multipart: %v", err)
		}
		if r.FormValue("image_type") != "message" {
			t.Errorf("image_type %s", r.FormValue("image_type"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"image_key":"img_v2_preview_` + strconv.Itoa(uploaded) + `"}}`))
	})
	mux.HandleFunc("/img/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0})
	})
	var payload map[string]any
	mux.HandleFunc("/hook", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if json.Unmarshal(raw, &payload) != nil {
			t.Errorf("payload %s", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	card := buildCard("呆咪", true, post{
		ID:     "1283000000000000001",
		Text:   "事件驱动毁灭之年\n\n三张配图都要出现在卡片里",
		PubTS:  1797732000,
		Jump:   "https://www.bilibili.com/opus/1283000000000000001",
		Images: []string{srv.URL + "/img/a.png", srv.URL + "/img/b.png", srv.URL + "/img/c.png"},
	}, post{})
	err := feishu{Webhook: srv.URL + "/hook", AppID: "cli_test", AppSecret: "secret", API: srv.URL, HTTP: srv.Client()}.Send(context.Background(), card)
	if err != nil {
		t.Fatal(err)
	}
	if uploaded != 3 {
		t.Fatalf("uploaded %d", uploaded)
	}
	raw, _ := json.Marshal(payload)
	text := string(raw)
	if strings.Contains(text, "查看配图") || strings.Contains(text, srv.URL+"/img/") {
		t.Fatalf("external image leaked: %s", text)
	}
	elements := payload["card"].(map[string]any)["elements"].([]any)
	imgs := 0
	for _, el := range elements {
		m := el.(map[string]any)
		if m["tag"] == "img" {
			imgs++
			if m["preview"] != true || m["img_key"] == "" {
				t.Fatalf("img %+v", m)
			}
		}
	}
	if imgs != 3 {
		t.Fatalf("img count %d payload %s", imgs, text)
	}
	action := elements[len(elements)-1].(map[string]any)
	btn := action["actions"].([]any)[0].(map[string]any)
	if btn["url"] != "https://www.bilibili.com/opus/1283000000000000001" || btn["text"].(map[string]any)["content"] != "查看当前动态" {
		t.Fatalf("button %+v", btn)
	}
}

func TestMissingAppCredentialsKeepsTextCard(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()
	card := buildCard("呆咪", true, post{ID: "1", Text: "事件驱动毁灭之年\n\n正文", Images: []string{"https://i0.hdslb.com/bfs/new_dyn/a.jpg"}, Jump: "https://www.bilibili.com/opus/1"}, post{})
	if err := (feishu{Webhook: srv.URL, HTTP: srv.Client()}).Send(context.Background(), card); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(payload)
	text := string(raw)
	if strings.Contains(text, `"tag":"img"`) || strings.Contains(text, "查看配图") || strings.Contains(text, "i0.hdslb.com") {
		t.Fatalf("unexpected image fallback %s", text)
	}
	if !strings.Contains(text, "事件驱动毁灭之年") {
		t.Fatalf("missing text %s", text)
	}
}

func TestFirstSyncAnnouncesLastDay(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Unix(1797800000, 0)
	recent := post{ID: "20", Author: "史诗级韭菜", Summary: "昨天的动态", Text: "昨天的动态\n\n正文", PubTS: now.Add(-20 * time.Hour).Unix(), Jump: "https://www.bilibili.com/opus/20"}
	old := post{ID: "21", Author: "史诗级韭菜", Summary: "更早", Text: "更早\n\n正文", PubTS: now.Add(-30 * time.Hour).Unix()}
	src := &memSource{items: []post{recent, old}, details: map[string]post{"20": recent, "21": old}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return now },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || !strings.Contains(send.cards[0].Title, "发布了新动态") || send.cards[0].Link != recent.Jump {
		t.Fatalf("%+v", send.cards)
	}
}

func TestFeishuSignAndReject(t *testing.T) {
	if feishuSign("1700000000", "secret") == "" {
		t.Fatal("empty sign")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()
	err := feishu{Webhook: srv.URL, HTTP: srv.Client()}.Send(context.Background(), card{Template: "blue", Title: "测试", Body: "正文", Link: "https://www.bilibili.com/opus/1"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConfigRejectsFastPoll(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 1\n  interval_seconds: 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("expected reject")
	}
}
