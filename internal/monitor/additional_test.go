package monitor

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 真实 feed/space 返回（mid 322005137，动态 1286457724380381191「老时间聊聊天」，已去掉头像等无关字段）。
const reserveFeedReal = `{"data": {"items": [{"id_str": "1286457724380381191", "type": "DYNAMIC_TYPE_DRAW", "basic": {"rid_str": "420409432", "comment_type": 11, "comment_id_str": "420409432", "like_icon": {"id": "0", "start_url": "", "action_url": "", "end_url": ""}, "in_audit": false, "is_only_fans": false, "editable": false, "open_app_extra": "", "jump_url": "//www.bilibili.com/opus/1286457724380381191", "aigc": false}, "visible": true, "modules": {"module_author": {"type": "AUTHOR_TYPE_NORMAL", "face": "https://i2.hdslb.com/bfs/face/5a9e33bec2c768cc2d56d80f370f5a33faa8d5b0.webp", "face_nft": false, "nft_info": {"region_type": 1, "region_icon": "https://i0.hdslb.com/bfs/activity-plat/static/20220506/334553dd7c506a92b88eaf4d59ac8b4d/j8AeXAkEul.gif", "region_show_status": 1}, "name": "史诗级韭菜", "label": "", "mid": 322005137, "jump_url": "//space.bilibili.com/322005137/dynamic", "pub_ts": "1798365180", "pub_time": "昨天 17:53", "pub_action": "", "pub_location_text": "", "pendant": {"pid": 1309287713, "name": "我滴个龟龟儿", "image": "https://i2.hdslb.com/bfs/garb/open/0924aaab71bc9dfe8e478f4de0feebf20ca35026.png", "expire": "0", "image_enhance": "https://i2.hdslb.com/bfs/garb/open/0924aaab71bc9dfe8e478f4de0feebf20ca35026.png", "image_enhance_frame": "", "n_pid": "1732181108001"}, "vip": {"type": 2, "status": 1, "due_date": "1825084800000", "vip_pay_type": 0, "theme_type": 0, "label": {"path": "http://i0.hdslb.com/bfs/vip/label_annual.png", "text": "年度大会员", "label_theme": "annual_vip", "text_color": "#FFFFFF", "bg_style": 1, "bg_color": "#FB7299", "border_color": "", "use_img_label": true, "img_label_uri_hans": "https://i0.hdslb.com/bfs/activity-plat/static/20220608/e369244d0b14644f5e1a06431e22a4d5/0DFy9BHgwE.gif", "img_label_uri_hant": "", "img_label_uri_hans_static": "https://i0.hdslb.com/bfs/vip/8d7e624d13d3e134251e4174a7318c19a8edbd71.png", "img_label_uri_hant_static": "https://i0.hdslb.com/bfs/activity-plat/static/20220614/e369244d0b14644f5e1a06431e22a4d5/uckjAv3Npy.png"}, "avatar_subscript": 1, "nickname_color": "#FB7299", "role": "3", "avatar_subscript_url": "", "tv_vip_status": 1, "tv_vip_pay_type": 0, "tv_due_date": "1822406400", "avatar_icon": {"icon_type": 1, "icon_resource": {"type": 0, "url": ""}}}, "official_verify": {"type": 0, "desc": ""}, "decoration_card": {"id": "72545", "item_id": "72545", "name": "抽象十二生肖第二弹", "card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "big_card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "card_type": "2", "expire_time": "0", "card_type_name": "免费", "jump_url": "https://www.bilibili.com/h5/mall/digital-card/home?act_id=105798&lottery_id=0&hybrid_set_header=2&anchor_task=1&navhide=1&f_source=garb&from=post&window_params=%7B%22type%22%3A2%2C%22mid%22%3A322005137%7D", "fan": {"is_fan": "1", "number": "5", "color": "#E5B261", "name": "XXXX", "num_desc": "000005", "num_prefix": "", "color_format": {"start_point": "0,0", "end_point": "100,100", "colors": ["#E29D2FFF", "#FDC773FF", "#FDC773FF", "#E19B2EFF"], "gradients": ["0", "33", "67", "100"]}}, "image_enhance": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "image_group": {"type": "1", "effect_visual": {"medal_image": "https://i0.hdslb.com/bfs/garb/open/f1568c505c3388a72d68dff8dc63eef7f14a4767.png", "color_theme": "#5060F6"}}}, "is_top": false, "views_text": "", "decorate_card": {"id": "72545", "item_id": "72545", "name": "抽象十二生肖第二弹", "card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "big_card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "card_type": "2", "expire_time": "0", "card_type_name": "免费", "jump_url": "https://www.bilibili.com/h5/mall/digital-card/home?act_id=105798&lottery_id=0&hybrid_set_header=2&anchor_task=1&navhide=1&f_source=garb&from=post&window_params=%7B%22type%22%3A2%2C%22mid%22%3A322005137%7D", "fan": {"is_fan": "1", "number": "5", "color": "#E5B261", "name": "XXXX", "num_desc": "000005", "num_prefix": "", "color_format": {"start_point": "0,0", "end_point": "100,100", "colors": ["#E29D2FFF", "#FDC773FF", "#FDC773FF", "#E19B2EFF"], "gradients": ["0", "33", "67", "100"]}}, "image_enhance": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "image_group": {"type": "1", "effect_visual": {"medal_image": "https://i0.hdslb.com/bfs/garb/open/f1568c505c3388a72d68dff8dc63eef7f14a4767.png", "color_theme": "#5060F6"}}}, "identity_badges": []}, "module_more": {"rcmd_text": "", "three_point_items": [{"label": "举报", "type": "THREE_POINT_REPORT", "params": {}, "jump_url": ""}]}, "module_dynamic": {"major": {"type": "MAJOR_TYPE_OPUS", "opus": {"jump_url": "//www.bilibili.com/opus/1286457724380381191", "title": "老时间聊聊天", "summary": {"text": "没有财富密码，有事就忙其它。\n\n感谢支持！", "rich_text_nodes": [{"text": "没有财富密码，有事就忙其它。\n\n感谢支持！", "orig_text": "没有财富密码，有事就忙其它。\n\n感谢支持！", "type": "RICH_TEXT_NODE_TYPE_TEXT", "jump_url": "", "icon_url": "", "icon_name": "", "rid": "", "pics": []}], "paragraphs": [], "has_more": false}, "style": 0, "pics": [], "fold_action": ["展开", "收起"]}}, "additional": {"type": "ADDITIONAL_TYPE_RESERVE", "reserve": {"title": "直播预约：每周聊聊天", "desc1": {"text": "12-27 19:30 直播", "style": 0, "jump_url": "", "icon_url": "", "visible": false}, "desc2": {"text": "389人预约", "style": 0, "jump_url": "", "icon_url": "", "visible": true}, "badge_text": "", "jump_url": "", "button": {"type": 2, "jump_url": "", "check": {"icon_url": "", "text": "已预约", "bg_style": 0, "toast": "", "disable": 0}, "uncheck": {"icon_url": "", "text": "已结束", "bg_style": 0, "toast": "直播已结束", "disable": 1}, "status": 1, "click_type": 0}, "rid": 5966265, "reserve_total": 389, "state": 0, "stype": 2, "up_mid": "322005137"}}}, "module_stat": {"forward": {"status": false, "count": 0, "forbidden": false, "disabled": false, "silent": false, "hidden": false}, "comment": {"status": false, "count": 18, "forbidden": false, "disabled": false, "silent": false, "hidden": false}, "like": {"status": false, "count": 132, "forbidden": false, "disabled": false, "silent": false, "hidden": false}}}}]}}`

// 真实 opus/detail 返回：预约卡片以正文段落 link_card（LINK_CARD_TYPE_RESERVE）出现。
const reserveDetailReal = `{"code": 0, "message": "0", "data": {"item": {"id_str": "1286457724380381191", "type": 0, "basic": {"comment_type": 11, "comment_id_str": "420409432", "title": "史诗级韭菜的动态 - 哔哩哔哩", "uid": "322005137", "collection_id": "0", "like_icon": {"id": "0", "start_url": "", "action_url": "", "end_url": ""}, "editable": false, "aigc": false, "open_app_extra": "", "rid_str": "420409432", "article_type": 0, "is_only_fans": false}, "modules": [{"module_type": "MODULE_TYPE_TITLE", "module_title": {"text": "老时间聊聊天", "tags": [], "category_name": "", "category_uri": ""}}, {"module_type": "MODULE_TYPE_AUTHOR", "module_author": {"type": "AUTHOR_TYPE_NORMAL", "face": "https://i2.hdslb.com/bfs/face/5a9e33bec2c768cc2d56d80f370f5a33faa8d5b0.webp", "face_nft": false, "nft_info": {"region_type": 1, "region_icon": "https://i0.hdslb.com/bfs/activity-plat/static/20220506/334553dd7c506a92b88eaf4d59ac8b4d/j8AeXAkEul.gif", "region_show_status": 1}, "name": "史诗级韭菜", "label": "", "mid": 322005137, "jump_url": "//space.bilibili.com/322005137", "pub_ts": "1798365180", "pub_time": "2026年12月27日 17:53", "pub_action": "", "pub_location_text": "", "pendant": {"pid": 1309287713, "name": "我滴个龟龟儿", "image": "https://i2.hdslb.com/bfs/garb/open/0924aaab71bc9dfe8e478f4de0feebf20ca35026.png", "expire": "0", "image_enhance": "https://i2.hdslb.com/bfs/garb/open/0924aaab71bc9dfe8e478f4de0feebf20ca35026.png", "image_enhance_frame": "", "n_pid": "1732181108001"}, "vip": {"type": 2, "status": 1, "due_date": "1825084800000", "vip_pay_type": 0, "theme_type": 0, "label": {"path": "http://i0.hdslb.com/bfs/vip/label_annual.png", "text": "年度大会员", "label_theme": "annual_vip", "text_color": "#FFFFFF", "bg_style": 1, "bg_color": "#FB7299", "border_color": "", "use_img_label": true, "img_label_uri_hans": "https://i0.hdslb.com/bfs/activity-plat/static/20220608/e369244d0b14644f5e1a06431e22a4d5/0DFy9BHgwE.gif", "img_label_uri_hant": "", "img_label_uri_hans_static": "https://i0.hdslb.com/bfs/vip/8d7e624d13d3e134251e4174a7318c19a8edbd71.png", "img_label_uri_hant_static": "https://i0.hdslb.com/bfs/activity-plat/static/20220614/e369244d0b14644f5e1a06431e22a4d5/uckjAv3Npy.png"}, "avatar_subscript": 1, "nickname_color": "#FB7299", "role": "3", "avatar_subscript_url": "", "tv_vip_status": 1, "tv_vip_pay_type": 0, "tv_due_date": "1822406400", "avatar_icon": {"icon_type": 1, "icon_resource": {"type": 0, "url": ""}}}, "official_verify": {"type": 0, "desc": ""}, "decoration_card": {"id": "72545", "item_id": "72545", "name": "抽象十二生肖第二弹", "card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "big_card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "card_type": "2", "expire_time": "0", "card_type_name": "免费", "jump_url": "https://www.bilibili.com/h5/mall/digital-card/home?act_id=105798&lottery_id=0&hybrid_set_header=2&anchor_task=1&navhide=1&f_source=garb&from=post&window_params=%7B%22type%22%3A2%2C%22mid%22%3A322005137%7D", "fan": {"is_fan": "1", "number": "5", "color": "#E5B261", "name": "XXXX", "num_desc": "000005", "num_prefix": "", "color_format": {"start_point": "0,0", "end_point": "100,100", "colors": ["#E29D2FFF", "#FDC773FF", "#FDC773FF", "#E19B2EFF"], "gradients": ["0", "33", "67", "100"]}}, "image_enhance": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "image_group": {"type": "1", "effect_visual": {"medal_image": "https://i0.hdslb.com/bfs/garb/open/f1568c505c3388a72d68dff8dc63eef7f14a4767.png", "color_theme": "#5060F6"}}}, "is_top": false, "views_text": "", "official": {"role": 1, "title": "bilibili 知名UP主", "desc": "", "type": 0}, "more": {"rcmd_text": "", "three_point_items": [{"label": "举报", "type": "THREE_POINT_REPORT", "params": {}, "jump_url": ""}]}, "decorate_card": {"id": "72545", "item_id": "72545", "name": "抽象十二生肖第二弹", "card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "big_card_url": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "card_type": "2", "expire_time": "0", "card_type_name": "免费", "jump_url": "https://www.bilibili.com/h5/mall/digital-card/home?act_id=105798&lottery_id=0&hybrid_set_header=2&anchor_task=1&navhide=1&f_source=garb&from=post&window_params=%7B%22type%22%3A2%2C%22mid%22%3A322005137%7D", "fan": {"is_fan": "1", "number": "5", "color": "#E5B261", "name": "XXXX", "num_desc": "000005", "num_prefix": "", "color_format": {"start_point": "0,0", "end_point": "100,100", "colors": ["#E29D2FFF", "#FDC773FF", "#FDC773FF", "#E19B2EFF"], "gradients": ["0", "33", "67", "100"]}}, "image_enhance": "https://i0.hdslb.com/bfs/garb/open/cf9c1357f5fb64479f66c78d9194bbca79fac1b5.png", "image_group": {"type": "1", "effect_visual": {"medal_image": "https://i0.hdslb.com/bfs/garb/open/f1568c505c3388a72d68dff8dc63eef7f14a4767.png", "color_theme": "#5060F6"}}}, "identity_badges": []}}, {"module_type": "MODULE_TYPE_CONTENT", "module_content": {"paragraphs": [{"para_type": 1, "align": 0, "format": {"align": 0}, "text": {"nodes": [{"type": "TEXT_NODE_TYPE_WORD", "word": {"words": "没有财富密码，有事就忙其它。\n\n感谢支持！", "font_size": 17, "color": "", "dark_color": "", "style": {"bold": false, "italic": false, "strikethrough": false, "underline": false, "background": ""}, "font_level": "regular", "translated_words": "", "bili_theme": ""}}]}}, {"para_type": 6, "align": 0, "link_card": {"card": {"type": "LINK_CARD_TYPE_RESERVE", "oid": "5966265", "reserve": {"title": "直播预约：每周聊聊天", "desc1": {"text": "12-27 19:30 直播", "style": 0, "jump_url": "", "icon_url": "", "visible": false}, "desc2": {"text": "389人预约", "style": 0, "jump_url": "", "icon_url": "", "visible": true}, "badge_text": "", "jump_url": "", "button": {"type": 2, "jump_url": "", "check": {"icon_url": "", "text": "已预约", "bg_style": 0, "toast": "", "disable": 0}, "uncheck": {"icon_url": "", "text": "已结束", "bg_style": 0, "toast": "直播已结束", "disable": 1}, "status": 1, "click_type": 0}, "rid": "5966265", "reserve_total": "389", "state": 0, "stype": 2, "up_mid": "322005137"}}}}]}}, {"module_type": "MODULE_TYPE_STAT", "module_stat": {"forward": {"status": false, "count": 0, "forbidden": false, "disabled": false, "silent": false, "hidden": false}, "comment": {"status": false, "count": 18, "forbidden": false, "disabled": false, "silent": false, "hidden": false}, "like": {"status": false, "count": 132, "forbidden": false, "disabled": false, "silent": false, "hidden": false}, "coin": {"status": false, "count": 0, "forbidden": false, "disabled": false, "silent": false, "hidden": true}, "favorite": {"status": false, "count": 0, "forbidden": false, "disabled": false, "silent": false, "hidden": false}}}]}}, "ttl": 1}`

func TestReserveAdditionalRealPayloadEndToEnd(t *testing.T) {
	items, err := parseSpaceFeed([]byte(reserveFeedReal))
	if err != nil || len(items) != 1 {
		t.Fatalf("parseSpaceFeed: %v %+v", err, items)
	}
	it := items[0]
	info := decodeAdditional(it.Additional)
	if info == nil || info.Type != "ADDITIONAL_TYPE_RESERVE" || info.Title != "直播预约：每周聊聊天" {
		t.Fatalf("feed additional not parsed: %q", it.Additional)
	}
	if strings.Join(info.Lines, "|") != "12-27 19:30 直播|389人预约|已结束" {
		t.Fatalf("unexpected reserve lines: %v", info.Lines)
	}

	det, err := parseDetail([]byte(reserveDetailReal))
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	dinfo := decodeAdditional(det.Additional)
	if dinfo == nil || dinfo.Type != "ADDITIONAL_TYPE_RESERVE" || dinfo.Title != "直播预约：每周聊聊天" || !strings.Contains(strings.Join(dinfo.Lines, "|"), "389人预约") {
		t.Fatalf("detail link_card reserve not parsed: %q text=%q", det.Additional, det.Text)
	}
	if !strings.Contains(det.Text, "没有财富密码") {
		t.Fatalf("detail text lost: %q", det.Text)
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
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 322005137, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, DetailRefreshCount: 5, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: &memSource{items: items, details: map[string]post{det.ID: det}}, Send: send,
		Now: func() time.Time { return time.Unix(1798365300, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 {
		t.Fatalf("expected 1 card, got %d", len(send.cards))
	}
	c := send.cards[0]
	if c.Template != "green" || c.Title != "📢 呆咪 发布了新动态" || !c.CompactImages {
		t.Fatalf("unexpected card header: %+v", c)
	}
	want := "📅 **预约** · 直播预约：每周聊聊天\n12-27 19:30 直播\n389人预约\n已结束"
	if !strings.HasSuffix(c.Body, "\n\n"+want) {
		t.Fatalf("additional block missing or misplaced:\n%s", c.Body)
	}
	if !strings.Contains(c.Body, "**老时间聊聊天**") || !strings.Contains(c.Body, "没有财富密码") {
		t.Fatalf("main body lost:\n%s", c.Body)
	}
	if !strings.HasPrefix(c.Footer, "🕐 2026-12-27 17:53") {
		t.Fatalf("unexpected footer %q", c.Footer)
	}
	saved, ok, err := st.Get(it.ID)
	if err != nil || !ok || decodeAdditional(saved.Additional) == nil {
		t.Fatalf("additional not persisted: ok=%v err=%v %q", ok, err, saved.Additional)
	}

	// 预约人数变化：静默更新，不发编辑通知。
	changed := items[0]
	changed.Additional = strings.ReplaceAll(changed.Additional, "389人预约", "512人预约")
	app.Source = &memSource{items: []post{changed}, details: map[string]post{det.ID: det}}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 {
		t.Fatalf("reserve count change must not push, got %d cards", len(send.cards))
	}
}

func TestAdditionalBackfillOnUpgradeDoesNotTriggerSpuriousEdit(t *testing.T) {
	items, err := parseSpaceFeed([]byte(reserveFeedReal))
	if err != nil {
		t.Fatal(err)
	}
	det, err := parseDetail([]byte(reserveDetailReal))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	st, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟升级前的旧库：删掉 additional 列，再重新打开触发自动迁移。
	if _, err := st.db.Exec(`ALTER TABLE dynamics DROP COLUMN additional`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = openStore(dbPath)
	if err != nil {
		t.Fatalf("reopen after dropping additional column: %v", err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	old := det
	old.Additional = ""
	old.Summary = items[0].Summary
	old.PubTS = items[0].PubTS
	h := fingerprint(old)
	if err := st.Save(row{post: old, Hash: h, NotifiedHash: h, Delivered: true, DetailAt: time.Unix(1798365200, 0)}); err != nil {
		t.Fatal(err)
	}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 322005137, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, DetailRefreshCount: 5, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: &memSource{items: items, details: map[string]post{det.ID: det}}, Send: send,
		Now: func() time.Time { return time.Unix(1798450500, 0) },
	}
	for i := 0; i < 2; i++ {
		if err := app.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(send.cards) != 0 {
		t.Fatalf("expected no spurious edit card on additional backfill, got: %+v", send.cards)
	}
	saved, ok, err := st.Get(old.ID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	info := decodeAdditional(saved.Additional)
	if info == nil || info.Title != "直播预约：每周聊聊天" {
		t.Fatalf("additional not backfilled: %q", saved.Additional)
	}
	if saved.NotifiedHash != h || saved.Hash != h {
		t.Fatalf("backfill must not change content hash: %s %s %s", h, saved.Hash, saved.NotifiedHash)
	}
}

func TestDetailWithoutAdditionalKeepsFeedAdditional(t *testing.T) {
	items, err := parseSpaceFeed([]byte(reserveFeedReal))
	if err != nil {
		t.Fatal(err)
	}
	bare := post{ID: items[0].ID, Author: "史诗级韭菜", Text: "老时间聊聊天\n\n没有财富密码，有事就忙其它。\n\n感谢支持！"}
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 322005137, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: &memSource{items: items, details: map[string]post{bare.ID: bare}}, Send: send,
		Now: func() time.Time { return time.Unix(1798365300, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || !strings.Contains(send.cards[0].Body, "📅 **预约** · 直播预约：每周聊聊天") {
		t.Fatalf("feed additional lost when detail lacks it: %+v", send.cards)
	}
}

func feedWithAdditional(id, additional string) []byte {
	return []byte(`{"data":{"items":[{"id_str":"` + id + `","type":"DYNAMIC_TYPE_DRAW","basic":{"jump_url":"//www.bilibili.com/opus/` + id + `"},"modules":{"module_author":{"name":"史诗级韭菜","pub_ts":1798450460},"module_dynamic":{"major":{"type":"MAJOR_TYPE_OPUS","opus":{"title":"附加卡片测试","summary":{"text":"正文内容"}}},"additional":` + additional + `}}}]}}`)
}

func TestAdditionalTypesVoteLotteryGoodsUGCCommonMatch(t *testing.T) {
	cases := []struct {
		name string
		add  string
		want []string
	}{
		{
			"vote", `{"type":"ADDITIONAL_TYPE_VOTE","vote":{"desc":"你更看好哪个市场？","join_num":321,"vote_id":99,"choice_cnt":3}}`,
			[]string{"📊 **投票** · 你更看好哪个市场？", "321人参与"},
		},
		{
			"lottery", `{"type":"ADDITIONAL_TYPE_LOTTERY","lottery":{"title":"互动抽奖","desc":{"text":"01-05 20:00 开奖"},"jump_url":"//www.bilibili.com/h5/lottery/result?business_id=1"}}`,
			[]string{"🎁 **互动抽奖** · 互动抽奖 [查看](https://www.bilibili.com/h5/lottery/result?business_id=1)", "01-05 20:00 开奖"},
		},
		{
			"upower_lottery", `{"type":"ADDITIONAL_TYPE_UPOWER_LOTTERY","upower_lottery":{"title":"充电专属抽奖","desc":"12-31 18:00 开奖"}}`,
			[]string{"⚡ **充电抽奖** · 充电专属抽奖", "12-31 18:00 开奖"},
		},
		{
			"goods", `{"type":"ADDITIONAL_TYPE_GOODS","goods":{"head_text":"UP主的推荐","items":[{"name":"商品A","price":"99"},{"name":"商品B","price":"¥12.5"},{"name":"商品C","price":"5"},{"name":"商品D","price":"6"}]}}`,
			[]string{"🛍️ **相关商品** · UP主的推荐", "商品A ¥99", "商品B ¥12.5", "商品C ¥5", "等共 4 件商品"},
		},
		{
			"ugc", `{"type":"ADDITIONAL_TYPE_UGC","ugc":{"head_text":"视频","title":"每周聊聊天 回放","desc_second":"12.3万播放","duration":"01:02:03","jump_url":"//www.bilibili.com/video/BV1xx411c7mD"}}`,
			[]string{"🎬 **相关视频** · 每周聊聊天 回放 [查看](https://www.bilibili.com/video/BV1xx411c7mD)", "12.3万播放", "时长 01:02:03"},
		},
		{
			"common", `{"type":"ADDITIONAL_TYPE_COMMON","common":{"head_text":"游戏","title":"某款游戏","desc1":{"text":"预约开启"},"desc2":"立即下载","jump_url":"https://www.bilibili.com/blackboard/game.html"}}`,
			[]string{"🔗 **相关卡片** · 某款游戏 [查看](https://www.bilibili.com/blackboard/game.html)", "游戏", "预约开启", "立即下载"},
		},
		{
			"match", `{"type":"ADDITIONAL_TYPE_MATCH","match":{"head_text":"赛事","match_info":{"title":"季后赛","home":{"name":"主队"},"away":{"name":"客队"},"status":"已结束"}}}`,
			[]string{"🏆 **赛事** · 赛事", "季后赛", "主队 vs 客队", "已结束"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items, err := parseSpaceFeed(feedWithAdditional("300", tc.add))
			if err != nil || len(items) != 1 {
				t.Fatalf("parse: %v %+v", err, items)
			}
			if items[0].Additional == "" {
				t.Fatalf("additional not parsed: %s", tc.add)
			}
			c := buildCard("呆咪", true, items[0], post{})
			block := strings.Join(tc.want, "\n")
			if !strings.HasSuffix(c.Body, "\n\n"+block) {
				t.Fatalf("unexpected block:\n%s\nwant suffix:\n%s", c.Body, block)
			}
			if !strings.Contains(c.Body, "正文内容") || c.Template != "green" {
				t.Fatalf("main card changed: %+v", c)
			}
		})
	}
}

func TestDetailModuleAdditionalAndPlainDynamicsUnchanged(t *testing.T) {
	detail := []byte(`{"data":{"item":{"id_str":"400","modules":[
		{"module_type":"MODULE_TYPE_TITLE","module_title":{"text":"投票动态"}},
		{"module_type":"MODULE_TYPE_AUTHOR","module_author":{"name":"史诗级韭菜","pub_ts":"1798450460"}},
		{"module_type":"MODULE_TYPE_CONTENT","module_content":{"paragraphs":[{"text":{"nodes":[{"word":{"words":"大家投一下"}}]}}]}},
		{"module_type":"MODULE_TYPE_ADDITIONAL","module_additional":{"type":"ADDITIONAL_TYPE_VOTE","vote":{"desc":"明天涨还是跌","join_num":8}}}
	]}}}`)
	p, err := parseDetail(detail)
	if err != nil {
		t.Fatal(err)
	}
	if info := decodeAdditional(p.Additional); info == nil || info.Title != "明天涨还是跌" {
		t.Fatalf("module_additional not parsed: %q", p.Additional)
	}

	plain := post{ID: "500", Author: "史诗级韭菜", Text: "普通动态\n\n正文", PubTS: 1798450460}
	c := buildCard("呆咪", true, plain, post{})
	if c.Body != "**普通动态**\n\n正文" {
		t.Fatalf("plain dynamic body changed: %q", c.Body)
	}
	video := post{ID: "501", Video: true, Text: "视频标题", Bvid: "BV1xx411c7mD"}
	if vc := buildCard("呆咪", true, video, post{}); vc.Body != "视频标题" || vc.CompactImages {
		t.Fatalf("plain video card changed: %+v", vc)
	}
}
