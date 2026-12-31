package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReadStatusTextShowsPIDAndVideoDuration(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := Status{
		UpdatedAt:    time.Now(),
		CardName:     "呆咪",
		Running:      true,
		PID:          9999,
		LastVideo:    true,
		LastDuration: "5:14",
		LastText:     "一条视频",
	}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(filepath.Join(dir, "var", "status.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := ReadStatusText(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "运行中：是") || !strings.Contains(text, "进程 PID：9999") || !strings.Contains(text, "视频时长 5:14") {
		t.Fatalf("%s", text)
	}
}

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
	if shown.Title != "📢 呆咪 发布了新视频" || shown.Button != "点击观看" || !shown.Primary || !strings.Contains(shown.Body, "**一条视频**") || !strings.Contains(shown.Body, "简介") || !strings.Contains(shown.Footer, "发布时间：") || !strings.Contains(shown.Footer, "视频时长：30:21") || shown.Images[0] != "https://i0.hdslb.com/a.jpg" {
		t.Fatalf("%+v", shown)
	}
	opusJump := []byte(`{"data":{"items":[{"id_str":"10","type":"DYNAMIC_TYPE_AV","modules":{"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","opus":{"jump_url":"//www.bilibili.com/opus/10"},"archive":{"title":"一条视频","cover":"https://i0.hdslb.com/a.jpg","duration":"30:21","bvid":"BV1yy","jump_url":"//www.bilibili.com/video/BV1yy"}}}}}]}}`)
	fixed, err := parseSpaceFeed(opusJump)
	if err != nil || fixed[0].Link() != "https://www.bilibili.com/video/BV1yy" || fixed[0].Duration != 1821 {
		t.Fatalf("%v %+v", err, fixed)
	}
	textOnly := []byte(`{"data":{"items":[{"id_str":"11","type":"DYNAMIC_TYPE_AV","modules":{"module_author":{"pub_ts":1797328440},"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{"title":"一条视频","desc":"-","cover":"http://i1.hdslb.com/bfs/archive/cover.jpg","duration_text":"05:14","bvid":"BV1zz","jump_url":"//www.bilibili.com/video/BV1zz/"}}}}}]}}`)
	fromText, err := parseSpaceFeed(textOnly)
	if err != nil || !fromText[0].Video || fromText[0].Duration != 314 || fromText[0].Images[0] != "https://i1.hdslb.com/bfs/archive/cover.jpg" {
		t.Fatalf("%v %+v", err, fromText)
	}
	shownText := buildCard("呆咪", true, fromText[0], post{})
	if !strings.Contains(shownText.Footer, "视频时长：5:14") || strings.Contains(shownText.Body, "\n\n-") || shownText.Link != "https://www.bilibili.com/video/BV1zz/" {
		t.Fatalf("%+v", shownText)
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
	if !strings.Contains(got.Body, "<font color='green'>**过去1-2个月内更是涌现出新世界发展、华发、华润置地一门三豪杰的壮举，导致彻底嫁不出去了**</font>") {
		t.Fatalf("missing insertion: %s", got.Body)
	}
	if !strings.Contains(got.Body, "<font color='red'>~~导致嫁不出去~~</font>") {
		t.Fatalf("missing deletion: %s", got.Body)
	}
	if !strings.Contains(got.Footer, "2026-12-10 12:17") || got.Button != "查看动态" || len(got.ImageGroups) != 1 || len(got.ImageGroups[0].URLs) != 1 || !got.CompactImages {
		t.Fatalf("time/button/images: %+v", got)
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
	if card.Template != "green" || card.Title != "📢 呆咪 发布了新动态" || card.Button != "查看动态" || len(card.Images) != 3 || !card.CompactImages {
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
	listErr error
	details map[string]post
	pinFn   func(context.Context, int, string) (pinInfo, bool, error)
}

func (m *memSource) List(context.Context, int64) ([]post, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return m.items, nil
}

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
	if len(send.cards) != 1 || !strings.Contains(send.cards[0].Title, "新置顶评论") || !strings.Contains(send.cards[0].Body, "lota") || send.cards[0].Button != "查看动态" || send.cards[0].Link == "" {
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
	grids := 0
	for _, el := range elements {
		m := el.(map[string]any)
		if m["tag"] == "img" || m["tag"] == "img_combination" {
			imgs++
		}
		if m["tag"] == "column_set" {
			grids++
			if m["horizontal_spacing"] != "default" || m["flex_mode"] != "none" {
				t.Fatalf("grid %+v", m)
			}
			cols := m["columns"].([]any)
			if len(cols) != 3 {
				t.Fatalf("grid columns %d", len(cols))
			}
			for i, col := range cols {
				img := col.(map[string]any)["elements"].([]any)[0].(map[string]any)
				if img["img_key"] != "img_v2_preview_"+strconv.Itoa(i+1) || img["preview"] != true {
					t.Fatalf("grid order %+v", img)
				}
			}
		}
	}
	if imgs != 0 || grids != 1 {
		t.Fatalf("img count %d grid count %d payload %s", imgs, grids, text)
	}
	action := elements[len(elements)-1].(map[string]any)
	btn := action["actions"].([]any)[0].(map[string]any)
	if btn["url"] != "https://www.bilibili.com/opus/1283000000000000001" || btn["text"].(map[string]any)["content"] != "查看动态" || btn["type"] != "default" {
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

func TestFourCardPayloadsMatchOldBot(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-test","expire":7200}`))
	})
	var uploaded int
	mux.HandleFunc("/open-apis/im/v1/images", func(w http.ResponseWriter, r *http.Request) {
		uploaded++
		_, _ = w.Write([]byte(`{"code":0,"data":{"image_key":"img_cover_` + strconv.Itoa(uploaded) + `"}}`))
	})
	mux.HandleFunc("/img/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0x00})
	})
	var payloads []map[string]any
	mux.HandleFunc("/hook", func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		payloads = append(payloads, payload)
		_, _ = w.Write([]byte(`{"code":0}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	sender := feishu{Webhook: srv.URL + "/hook", AppID: "cli_test", AppSecret: "secret", API: srv.URL, HTTP: srv.Client()}
	cover := srv.URL + "/img/cover.jpg"
	cards := []card{
		buildCard("呆咪", true, post{ID: "1", Text: "事件驱动毁灭之年\n\n正文", PubTS: 1797732000, Jump: "https://www.bilibili.com/opus/1", Images: []string{srv.URL + "/img/a.jpg", srv.URL + "/img/b.jpg", srv.URL + "/img/c.jpg"}}, post{}),
		buildCard("呆咪", false, post{ID: "1", Text: "标题\n\n新句子", PubTS: 1797732000, Jump: "https://www.bilibili.com/opus/1", Images: []string{cover}}, post{Text: "标题\n\n旧句子"}),
		buildPinCard("呆咪", post{ID: "1", Jump: "https://www.bilibili.com/opus/1", PinText: "置顶评论", PinUser: "lota", PinLikes: 10, PinReplies: 12, PinAt: 1796700000}),
		buildCard("呆咪", true, post{ID: "9", Video: true, Text: "一条视频\n\n简介", PubTS: 1797328440, Duration: 1821, Jump: "https://www.bilibili.com/video/BV1xx", Images: []string{cover}}, post{}),
	}
	for _, c := range cards {
		if err := sender.Send(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	if len(payloads) != 4 {
		t.Fatalf("payloads %d", len(payloads))
	}
	assertCard := func(payload map[string]any, template, title, button, link string, wantImg bool, footerBits ...string) {
		card := payload["card"].(map[string]any)
		header := card["header"].(map[string]any)
		if header["template"] != template || header["title"].(map[string]any)["content"] != title {
			t.Fatalf("header %+v", header)
		}
		elements := card["elements"].([]any)
		if elements[0].(map[string]any)["tag"] != "div" {
			t.Fatalf("body first %+v", elements[0])
		}
		imgAt := -1
		footerAt := -1
		for i, el := range elements {
			m := el.(map[string]any)
			if m["tag"] == "column_set" {
				// 第一条卡片有 3 张动态配图，应排成一行三列分栏网格，每张都可点击预览。
				if imgAt < 0 {
					imgAt = i
				}
				cols := m["columns"].([]any)
				if template != "green" || m["horizontal_spacing"] != "default" || len(cols) != 3 {
					t.Fatalf("three dynamic images should use three-column grid %+v", m)
				}
				for _, col := range cols {
					img := col.(map[string]any)["elements"].([]any)[0].(map[string]any)
					if img["tag"] != "img" || img["preview"] != true || img["scale_type"] != "crop_center" || img["size"] != "large" {
						t.Fatalf("grid image %+v", img)
					}
				}
			}
			if m["tag"] == "img" {
				if imgAt < 0 {
					imgAt = i
				}
				if m["preview"] != true {
					t.Fatalf("preview %+v", m)
				}
				compact := template != "blue"
				if compact && (m["scale_type"] != "crop_center" || m["size"] != "large" || m["mode"] != nil || m["compact_width"] != nil) {
					t.Fatalf("dynamic image should use scale_type=crop_center size=large %+v", m)
				}
				if !compact && (m["scale_type"] != nil || m["size"] != nil || m["compact_width"] != nil || m["mode"] != "fit_horizontal") {
					t.Fatalf("video cover should stay wide fit_horizontal %+v", m)
				}
			}
			if m["tag"] == "div" && i > 0 {
				footerAt = i
			}
		}
		if wantImg && imgAt < 1 {
			t.Fatalf("missing inline image %+v", elements)
		}
		if wantImg && footerAt >= 0 && footerAt < imgAt {
			t.Fatalf("image should sit before time %+v", elements)
		}
		last := elements[len(elements)-1].(map[string]any)
		btn := last["actions"].([]any)[0].(map[string]any)
		if btn["text"].(map[string]any)["content"] != button || btn["url"] != link {
			t.Fatalf("button %+v", btn)
		}
		raw, _ := json.Marshal(payload)
		text := string(raw)
		plain := strings.ReplaceAll(strings.ReplaceAll(text, `\u003c`, "<"), `\u003e`, ">")
		if strings.Contains(plain, "查看配图") || strings.Contains(plain, "space.bilibili.com") {
			t.Fatalf("bad fallback %s", text)
		}
		for _, bit := range footerBits {
			if !strings.Contains(plain, bit) {
				t.Fatalf("missing %s in %s", bit, text)
			}
		}
	}
	assertCard(payloads[0], "green", "📢 呆咪 发布了新动态", "查看动态", "https://www.bilibili.com/opus/1", true, "🕐 ", "事件驱动毁灭之年")
	assertCard(payloads[1], "yellow", "✏️ 呆咪 编辑了动态", "查看动态", "https://www.bilibili.com/opus/1", true, "<font color='green'>", "<font color='red'>")
	assertCard(payloads[2], "orange", "📌 呆咪 的动态有新置顶评论", "查看动态", "https://www.bilibili.com/opus/1", false, "lota", "👍 10", "💬 12", "🕐 ")
	assertCard(payloads[3], "blue", "📢 呆咪 发布了新视频", "点击观看", "https://www.bilibili.com/video/BV1xx", true, "简介", "发布时间：", "视频时长：30:21")
}

func TestKnownVideoRecoversDurationAndImagesWithoutResend(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	stored := post{ID: "9", Author: "史诗级韭菜", Summary: "一条视频", Text: "一条视频\n\n简介", PubTS: 1797328440, Jump: "https://www.bilibili.com/video/BV1xx", Video: true, Ready: true, Images: []string{"https://i0.hdslb.com/bfs/archive/cover.jpg"}}
	hash := fingerprint(stored)
	if err := st.Save(row{post: stored, Hash: hash, NotifiedHash: hash, Delivered: true, DetailAt: time.Unix(1797328440, 0)}); err != nil {
		t.Fatal(err)
	}
	listed := stored
	listed.Duration = 314
	listed.Images = []string{"https://i0.hdslb.com/bfs/archive/cover.jpg"}
	src := &memSource{items: []post{listed}, details: map[string]post{"9": listed}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 0 {
		t.Fatalf("resent %+v", send.cards)
	}
	got, ok, err := st.Get("9")
	if err != nil || !ok || got.Duration != 314 || len(got.Images) != 1 || !got.Video {
		t.Fatalf("video fields not recovered: %v %+v", err, got)
	}
}

func TestKnownPostMergesMissingImagesWithoutResend(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	stored := post{ID: "3", Author: "史诗级韭菜", Summary: "事件驱动毁灭之年", Text: "事件驱动毁灭之年\n\n正文", PubTS: 1797732000, Jump: "https://www.bilibili.com/opus/3", Images: []string{"https://i0.hdslb.com/bfs/new_dyn/a.jpg"}}
	hash := fingerprint(stored)
	if err := st.Save(row{post: stored, Hash: hash, NotifiedHash: hash, Delivered: true, DetailAt: time.Unix(1797732000, 0)}); err != nil {
		t.Fatal(err)
	}
	listed := stored
	listed.Images = []string{"https://i0.hdslb.com/bfs/new_dyn/a.jpg", "https://i0.hdslb.com/bfs/new_dyn/b.jpg", "https://i0.hdslb.com/bfs/new_dyn/c.jpg"}
	src := &memSource{items: []post{listed}, details: map[string]post{"3": listed}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 0 {
		t.Fatalf("resent %+v", send.cards)
	}
	got, ok, err := st.Get("3")
	if err != nil || !ok || len(got.Images) != 3 {
		t.Fatalf("images not merged: %v %+v", err, got)
	}
}

func TestUndeliveredVideoSendsRecoveredDuration(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	stored := post{ID: "9", Author: "史诗级韭菜", Summary: "一条视频", Text: "一条视频\n\n简介", PubTS: 1797732000, Jump: "https://www.bilibili.com/video/BV1xx", Video: true, Ready: true, Images: []string{"https://i0.hdslb.com/bfs/archive/cover.jpg"}}
	if err := st.Save(row{post: stored, Hash: fingerprint(stored), DetailAt: time.Unix(1797732000, 0)}); err != nil {
		t.Fatal(err)
	}
	listed := stored
	listed.Duration = 314
	src := &memSource{items: []post{listed}, details: map[string]post{"9": listed}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797735600, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || send.cards[0].Button != "点击观看" || !strings.Contains(send.cards[0].Footer, "视频时长：5:14") {
		t.Fatalf("%+v", send.cards)
	}
}

func TestKnownPostRecoversImagesWithoutResend(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	stored := post{ID: "3", Author: "史诗级韭菜", Summary: "事件驱动毁灭之年", Text: "事件驱动毁灭之年\n\n正文", PubTS: 1797732000, Jump: "https://www.bilibili.com/opus/3"}
	hash := fingerprint(stored)
	if err := st.Save(row{post: stored, Hash: hash, NotifiedHash: hash, Delivered: true, DetailAt: time.Unix(1797732000, 0)}); err != nil {
		t.Fatal(err)
	}
	listed := stored
	listed.Images = []string{"https://i0.hdslb.com/bfs/new_dyn/a.jpg", "https://i0.hdslb.com/bfs/new_dyn/b.jpg", "https://i0.hdslb.com/bfs/new_dyn/c.jpg"}
	src := &memSource{items: []post{listed}, details: map[string]post{"3": listed}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 0 {
		t.Fatalf("resent %+v", send.cards)
	}
	got, ok, err := st.Get("3")
	if err != nil || !ok || len(got.Images) != 3 {
		t.Fatalf("images not recovered: %v %+v", err, got)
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

func TestEmptySpaceFeedIsNotASuccessfulPoll(t *testing.T) {
	empty := []byte(`{"code":0,"message":"0","ttl":1,"data":{"has_more":false,"items":[],"offset":""}}`)
	n, err := spaceFeedItemCount(empty)
	if err != nil || n != 0 {
		t.Fatalf("count %d %v", n, err)
	}
	posts, err := parseSpaceFeed(empty)
	if err != nil || len(posts) != 0 {
		t.Fatalf("parsed %+v %v", posts, err)
	}

	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "var", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	known := post{ID: "1283927035171831824", Author: "史诗级韭菜", Summary: "【直播回放】每周聊聊天 2026年12月20日19点场", Text: "【直播回放】每周聊聊天 2026年12月20日19点场", PubTS: 1797775958, Video: true, Duration: 8731, Ready: true}
	if err := st.Save(row{post: known, Hash: fingerprint(known), NotifiedHash: fingerprint(known), Delivered: true, DetailAt: time.Unix(1797775958, 0)}); err != nil {
		t.Fatal(err)
	}
	src := &memSource{listErr: &biliError{Code: -1, Text: "动态列表是空的：B 站返回 code 0 且 items 为空", Retry: true}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test", SQLitePath: filepath.Join(dir, "var", "state.db")},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797777000, 0) },
		state: Status{LastOpus: known.ID, LastText: known.Summary, Pinned: "最终的投资", Author: known.Author},
	}
	err = app.Poll(context.Background())
	if err == nil || err.Error() != "动态列表是空的：B 站返回 code 0 且 items 为空" {
		t.Fatalf("poll err %v", err)
	}
	app.note(err, 2*time.Minute)
	if app.state.LastOpus != known.ID || app.state.LastText != known.Summary || app.state.Pinned != "最终的投资" {
		t.Fatalf("lost last known %+v", app.state)
	}
	if !app.state.LastVideo || app.state.LastDuration != "2:25:31" {
		t.Fatalf("video duration %+v", app.state)
	}
	if app.state.LastError != err.Error() {
		t.Fatalf("status %q", app.state.LastError)
	}
	if len(send.cards) != 0 {
		t.Fatalf("resent %+v", send.cards)
	}
}

func TestEnvFileWiderThan600IsRejected(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("FEISHU_WEBHOOK=\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil || !strings.Contains(err.Error(), ".env") || strings.Contains(err.Error(), "FEISHU") {
		t.Fatalf("wide env accepted or secret leaked: %v", err)
	}
	if err := os.Chmod(envPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err != nil {
		t.Fatal(err)
	}
}

func TestInstanceLockRejectsSecondHolder(t *testing.T) {
	if dir := os.Getenv("MONITOR_LOCK_HELPER"); dir != "" {
		lock, err := AcquireInstanceLock(dir)
		if err != nil {
			os.Exit(2)
		}
		defer lock.Close()
		if err := os.WriteFile(filepath.Join(dir, "held"), []byte("1"), 0o600); err != nil {
			os.Exit(3)
		}
		time.Sleep(2 * time.Second)
		os.Exit(0)
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=TestInstanceLockRejectsSecondHolder")
	cmd.Env = append(os.Environ(), "MONITOR_LOCK_HELPER="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "held")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper did not take the lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	lock, err := AcquireInstanceLock(dir)
	if err == nil {
		_ = lock.Close()
		t.Fatal("second lock succeeded")
	}
	if !strings.Contains(err.Error(), "已有发送进程") {
		t.Fatalf("lock error %v", err)
	}
}

func TestRotateLogKeepsBoundedBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "monitor.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RotateLog(path, 32, 2); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != 0 {
		t.Fatalf("active log not truncated: %v %+v", err, info)
	}
	backup, err := os.ReadFile(path + ".1")
	if err != nil || len(backup) != 64 {
		t.Fatalf("backup %v %d", err, len(backup))
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("b", 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RotateLog(path, 32, 2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("c", 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RotateLog(path, 32, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Fatal("kept more backups than the limit")
	}
	second, err := os.ReadFile(path + ".2")
	if err != nil || string(second) != strings.Repeat("b", 64) {
		t.Fatalf("oldest kept backup %v %q", err, second)
	}
}

func TestStatusRecordsSuccessPendingAndWait(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1797800000, 0)
	item := post{ID: "20", Author: "史诗级韭菜", Summary: "新动态", Text: "新动态\n\n正文", PubTS: now.Unix(), Jump: "https://www.bilibili.com/opus/20", Ready: true}
	src := &memSource{items: []post{item}, details: map[string]post{"20": item}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return now },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	app.note(nil, time.Minute)
	got := app.snapshot()
	if !got.LastListOK.Equal(now) || got.Pending != 0 || got.WaitSeconds != 60 || got.NextPollAt.IsZero() {
		t.Fatalf("success status %+v", got)
	}
	src.listErr = &biliError{Code: -1, Text: "动态列表是空的：B 站返回 code 0 且 items 为空", Retry: true}
	if err := st.Enqueue("new", item, post{}); err != nil {
		t.Fatal(err)
	}
	send.cards = nil
	app.Send = failSend{}
	pollErr := app.Poll(context.Background())
	if pollErr == nil {
		t.Fatal("expected poll failure")
	}
	app.note(pollErr, 2*time.Minute)
	got = app.snapshot()
	if !got.LastListOK.Equal(now) || got.Pending != 1 || got.WaitSeconds != 120 || got.LastError == "" {
		t.Fatalf("failure status %+v", got)
	}
	if got.NextPollAt.Before(now.Add(2 * time.Minute)) {
		t.Fatalf("next poll %s", got.NextPollAt)
	}
}

func TestHealthFailsOnErrorOrStaleSuccess(t *testing.T) {
	now := time.Unix(1797800000, 0)
	fresh := Status{Interval: 60, UpdatedAt: now, LastListOK: now.Add(-time.Minute)}
	if err := fresh.Health(now); err != nil {
		t.Fatal(err)
	}
	failed := fresh
	failed.LastError = "动态列表是空的：B 站返回 code 0 且 items 为空"
	if err := failed.Health(now); err == nil {
		t.Fatal("error status accepted")
	}
	stale := fresh
	stale.LastListOK = now.Add(-10 * time.Minute)
	if err := stale.Health(now); err == nil {
		t.Fatal("stale success accepted")
	}
	if fresh.Live(now) != true {
		t.Fatal("live window changed")
	}
}

type failSend struct{}

func (failSend) Send(context.Context, card) error { return fmt.Errorf("飞书暂时不可用") }

func TestConfigRejectsFastPoll(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 1\n  interval_seconds: 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("expected reject")
	}
}
