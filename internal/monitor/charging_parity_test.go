package monitor

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChargingDynamicRealPayloadParityAndSurpass(t *testing.T) {
	// Based on real 2026-12-28 17:34 charging dynamic 1286823999238570005 from mid 322005137.
	feed := []byte(`{"data":{"items":[{
		"id_str":"1286823999238570005",
		"type":"DYNAMIC_TYPE_DRAW",
		"basic":{
			"comment_type":11,
			"comment_id_str":"420513703",
			"is_only_fans":true,
			"jump_url":"//www.bilibili.com/opus/1286823999238570005"
		},
		"modules":{
			"module_author":{
				"name":"史诗级韭菜",
				"pub_ts":"1798450460",
				"pub_time":"46分钟前",
				"icon_badge":{"text":"充电专属"}
			},
			"module_dynamic":{
				"major":{
					"type":"MAJOR_TYPE_BLOCKED",
					"blocked":{
						"blocked_type":3,
						"title":"史诗级铁粉专属动态",
						"hint_message":"加入当前UP主的「6元档包月充电」即可解锁观看",
						"button":{"text":"6元充电","jump_url":"https://www.bilibili.com/h5/upower/index?mid=322005137"}
					}
				}
			}
		}
	}]}}`)

	items, err := parseSpaceFeed(feed)
	if err != nil {
		t.Fatalf("parseSpaceFeed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	it := items[0]
	if !it.Charging || it.Link() != "https://www.bilibili.com/opus/1286823999238570005" {
		t.Fatalf("unexpected feed item: %+v", it)
	}
	if !strings.Contains(it.ChargingHint, "史诗级铁粉专属动态") || !strings.Contains(it.ChargingHint, "6元档包月充电") {
		t.Fatalf("missing charging hint: %q", it.ChargingHint)
	}

	detail := []byte(`{"data":{"item":{
		"id_str":"1286823999238570005",
		"basic":{
			"comment_type":11,
			"comment_id_str":"420513703",
			"is_only_fans":true
		},
		"modules":[
			{"module_type":"MODULE_TYPE_TITLE","module_title":{"text":"持仓更新！"}},
			{"module_type":"MODULE_TYPE_AUTHOR","module_author":{
				"name":"史诗级韭菜",
				"jump_url":"//space.bilibili.com/322005137",
				"pub_ts":"1798450460",
				"pub_time":"2026年12月28日 17:34",
				"icon_badge":{"text":"充电专属"}
			}},
			{"module_type":"MODULE_TYPE_BLOCKED","module_blocked":{
				"blocked_type":1,
				"title":"",
				"hint_message":"史诗级铁粉专属动态\n加入当前UP主的6元档包月充电即可解锁观看",
				"button":{"text":"6元充电"}
			}}
		]
	}}}`)

	det, err := parseDetail(detail)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if !det.Charging || det.Text != "持仓更新！" {
		t.Fatalf("unexpected detail: %+v", det)
	}

	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	src := &memSource{items: items, details: map[string]post{det.ID: det}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 322005137, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send,
		Now: func() time.Time { return time.Unix(1798450500, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 {
		t.Fatalf("expected 1 card, got %d", len(send.cards))
	}
	c := send.cards[0]
	if c.Template != "orange" || c.Title != "⚡ 呆咪 发布了充电专属动态" || c.Button != "查看动态" || !c.CompactImages {
		t.Fatalf("unexpected card header/meta: %+v", c)
	}
	if c.Link != "https://www.bilibili.com/opus/1286823999238570005" {
		t.Fatalf("unexpected link: %s", c.Link)
	}
	if !strings.Contains(c.Body, "⚡ **【充电专属】**") || !strings.Contains(c.Body, "**持仓更新！**") || !strings.Contains(c.Body, "🔒 史诗级铁粉专属动态 · 加入当前UP主的6元档包月充电即可解锁观看") {
		t.Fatalf("unexpected card body:\n%s", c.Body)
	}
	if c.Footer != "🕐 2026-12-28 17:34" {
		t.Fatalf("unexpected footer: %q", c.Footer)
	}

	saved, ok, err := st.Get(det.ID)
	if err != nil || !ok || !saved.Charging || !strings.Contains(saved.ChargingHint, "6元档包月充电") {
		t.Fatalf("unexpected store row: ok=%v err=%v row=%+v", ok, err, saved)
	}
}

func TestChargingDynamicTitlelessLockedAndUnlockedAndEdited(t *testing.T) {
	titleless := []byte(`{"data":{"item":{
		"id_str":"1286823999238570999",
		"basic":{"is_only_fans":true},
		"modules":[
			{"module_author":{"name":"史诗级韭菜","pub_ts":"1798450460","icon_badge":{"text":"充电专属"}}},
			{"module_blocked":{"blocked_type":1,"hint_message":"充电后可查看"}}
		]
	}}}`)
	p, err := parseDetail(titleless)
	if err != nil {
		t.Fatalf("titleless charging parseDetail should succeed: %v", err)
	}
	if !p.Charging || p.Summary != "【充电专属】" {
		t.Fatalf("unexpected titleless post: %+v", p)
	}
	c := buildCard("呆咪", true, p, post{})
	if c.Template != "orange" || c.Title != "⚡ 呆咪 发布了充电专属动态" || !strings.Contains(c.Body, "⚡ **【充电专属】**") || !strings.Contains(c.Body, "🔒 充电后可查看") {
		t.Fatalf("unexpected titleless card: %+v", c)
	}

	unlocked := []byte(`{"data":{"item":{
		"id_str":"1286823999238570888",
		"basic":{"is_only_fans":true},
		"modules":[
			{"module_title":{"text":"持仓更新！"}},
			{"module_author":{"name":"史诗级韭菜","pub_ts":"1798450460","icon_badge":{"text":"充电专属"}}},
			{"module_content":{"paragraphs":[
				{"text":{"nodes":[{"word":{"words":"本周港股仓位维持 60%，新增一只高股息标的。"}}]}},
				{"pic":{"pics":[{"url":"https://i0.hdslb.com/bfs/new_dyn/pos1.png"}]}}
			]}}
		]
	}}}`)
	up, err := parseDetail(unlocked)
	if err != nil {
		t.Fatalf("unlocked parseDetail: %v", err)
	}
	uc := buildCard("呆咪", true, up, post{})
	if uc.Template != "orange" || !strings.Contains(uc.Body, "⚡ **【充电专属】**") || !strings.Contains(uc.Body, "**持仓更新！**") || !strings.Contains(uc.Body, "本周港股仓位维持 60%") || strings.Contains(uc.Body, "🔒") || len(uc.Images) != 1 || !uc.CompactImages {
		t.Fatalf("unexpected unlocked card: %+v", uc)
	}

	prev := up
	curr := up
	curr.Text = "持仓更新！\n\n本周港股仓位调整至 65%，新增一只高股息标的。"
	ec := buildCard("呆咪", false, curr, prev)
	if ec.Template != "yellow" || ec.Title != "✏️ 呆咪 编辑了充电专属动态" || !strings.Contains(ec.Body, "⚡ **【充电专属】**") || !strings.Contains(ec.Body, "<font color='green'>") {
		t.Fatalf("unexpected edited charging card: %+v", ec)
	}
}

func TestChargingBackfillDoesNotTriggerSpuriousEdit(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	existing := post{ID: "1286823999238570005", Author: "史诗级韭菜", PubTS: 1798450460, Summary: "持仓更新！", Text: "持仓更新！", Jump: "//space.bilibili.com/322005137"}
	h := fingerprint(existing)
	if err := st.Save(row{post: existing, Hash: h, NotifiedHash: h, Delivered: true, DetailAt: time.Unix(1798450460, 0)}); err != nil {
		t.Fatal(err)
	}
	feedItem := post{ID: "1286823999238570005", Author: "史诗级韭菜", PubTS: 1798450460, Charging: true, ChargingHint: "史诗级铁粉专属动态", Jump: "//www.bilibili.com/opus/1286823999238570005"}
	detItem := feedItem
	detItem.Text = "持仓更新！"
	detItem.Summary = "持仓更新！"

	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 322005137, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: &memSource{items: []post{feedItem}, details: map[string]post{detItem.ID: detItem}}, Send: send,
		Now: func() time.Time { return time.Unix(1798450500, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 0 {
		t.Fatalf("expected no spurious edit card on charging backfill, got: %+v", send.cards)
	}
	saved, ok, err := st.Get(existing.ID)
	if err != nil || !ok || !saved.Charging {
		t.Fatalf("expected charging backfilled in store: ok=%v err=%v row=%+v", ok, err, saved)
	}
}

func TestChargingVideoForwardArticleAndLiveCards(t *testing.T) {
	chVideo := []byte(`{"data":{"items":[{
		"id_str":"201",
		"type":"DYNAMIC_TYPE_AV",
		"basic":{"is_only_fans":true},
		"modules":{
			"module_author":{"pub_ts":1798450460,"icon_badge":{"text":"充电专属"}},
			"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{
				"title":"深度复盘",
				"desc":"铁粉专享视频",
				"cover":"https://i0.hdslb.com/v.jpg",
				"duration":600,
				"bvid":"BV1charge",
				"badge":{"text":"充电专属"}
			}}}
		}
	}]}}`)
	vp, err := parseSpaceFeed(chVideo)
	if err != nil || len(vp) != 1 || !vp[0].Video || !vp[0].Charging {
		t.Fatalf("charging video parse: %v %+v", err, vp)
	}
	vc := buildCard("呆咪", true, vp[0], post{})
	if vc.Template != "orange" || vc.Title != "⚡ 呆咪 发布了充电专属视频" || vc.Button != "点击观看" || !vc.Primary || vc.CompactImages || !strings.Contains(vc.Body, "⚡ **【充电专属】**") || !strings.Contains(vc.Footer, "视频时长：10:00") {
		t.Fatalf("charging video card: %+v", vc)
	}

	fwd := []byte(`{"data":{"items":[{
		"id_str":"202",
		"type":"DYNAMIC_TYPE_FORWARD",
		"basic":{"jump_url":"//www.bilibili.com/opus/202"},
		"modules":{
			"module_author":{"name":"史诗级韭菜","pub_ts":1798450460},
			"module_dynamic":{"desc":{"text":"这个数据很关键"}}
		},
		"orig":{
			"id_str":"199",
			"type":"DYNAMIC_TYPE_DRAW",
			"modules":{
				"module_author":{"name":"原博主"},
				"module_dynamic":{"major":{"opus":{"title":"港股回购统计","summary":{"text":"全年回购创新高"},"pics":[{"url":"https://i0.hdslb.com/orig.png"}]}}}
			}
		}
	}]}}`)
	fp, err := parseSpaceFeed(fwd)
	if err != nil || len(fp) != 1 || fp[0].Kind != postKindForward || !fp[0].Ready || len(fp[0].Images) != 0 || fp[0].Orig == "" {
		t.Fatalf("forward parse: %v %+v", err, fp)
	}
	fc := buildCard("呆咪", true, fp[0], post{})
	if fc.Template != "indigo" || fc.Title != "🔁 呆咪 转发了动态" || !fc.CompactImages || !strings.Contains(fc.Body, "这个数据很关键") || !strings.Contains(fc.Quote, "港股回购统计") || len(fc.Actions) != 2 {
		t.Fatalf("forward card: %+v", fc)
	}

	art := []byte(`{"data":{"items":[{
		"id_str":"203",
		"type":"DYNAMIC_TYPE_ARTICLE",
		"modules":{
			"module_author":{"name":"史诗级韭菜","pub_ts":1798450460},
			"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARTICLE","article":{
				"title":"2026 年度投资复盘",
				"desc":"全文约八千字",
				"covers":["https://i0.hdslb.com/art.jpg"],
				"jump_url":"//www.bilibili.com/read/cv12345"
			}}}
		}
	}]}}`)
	ap, err := parseSpaceFeed(art)
	if err != nil || len(ap) != 1 || ap[0].Kind != postKindArticle {
		t.Fatalf("article parse: %v %+v", err, ap)
	}
	ac := buildCard("呆咪", true, ap[0], post{})
	if ac.Template != "wathet" || ac.Title != "📝 呆咪 发布了新专栏" || ac.Button != "阅读专栏" || !ac.CompactImages || ac.Link != "https://www.bilibili.com/read/cv12345" {
		t.Fatalf("article card: %+v", ac)
	}

	live := []byte(`{"data":{"items":[{
		"id_str":"204",
		"type":"DYNAMIC_TYPE_LIVE_RCMD",
		"modules":{
			"module_author":{"name":"史诗级韭菜","pub_ts":1798450460},
			"module_dynamic":{"major":{"type":"MAJOR_TYPE_LIVE_RCMD","live_rcmd":{
				"content":"{\"live_play_info\":{\"title\":\"每周聊聊天\",\"cover\":\"https://i0.hdslb.com/live.jpg\",\"link\":\"//live.bilibili.com/23564349\"}}"
			}}}
		}
	}]}}`)
	lp, err := parseSpaceFeed(live)
	if err != nil || len(lp) != 1 || lp[0].Kind != postKindLive || !lp[0].Ready {
		t.Fatalf("live parse: %v %+v", err, lp)
	}
	lc := buildCard("呆咪", true, lp[0], post{})
	if lc.Template != "red" || lc.Title != "🔴 呆咪 分享了直播" || lc.Button != "进入直播间" || !lc.Primary || lc.CompactImages || lc.Link != "https://live.bilibili.com/23564349" {
		t.Fatalf("live card: %+v", lc)
	}
}
