package monitor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestForwardCardStructuredQuoteAndTwoButtons(t *testing.T) {
	feed := []byte(`{"data":{"items":[{
		"id_str":"1290000000000000001",
		"type":"DYNAMIC_TYPE_FORWARD",
		"basic":{"jump_url":"//www.bilibili.com/opus/1290000000000000001"},
		"modules":{
			"module_author":{"name":"史诗级韭菜","pub_ts":1798695360},
			"module_dynamic":{"desc":{"text":"由于个人养老金新增了重疾和失去劳动能力的条款。所以这同时拥有变成了大约7折现金价值的重疾险和意外伤害险的功能。加上退休时候还本金的两全给付的功能。\n\n所以我觉得没那么糟糕，尤其是可以自己选被动基金，随时买入卖出。被动基金费率还是全国最低。"}}
		},
		"orig":{
			"id_str":"1289999999999999999",
			"type":"DYNAMIC_TYPE_DRAW",
			"basic":{"jump_url":"//www.bilibili.com/opus/1289999999999999999"},
			"modules":{
				"module_author":{"name":"史诗级韭菜"},
				"module_dynamic":{"major":{"opus":{
					"title":"今天应该是最后一天认购个人养老金",
					"summary":{"text":"每年最多1.2万额度\n\n30%以上税率的可以考虑买，不过钱进去只有大病、退休、出国、失去劳动能力几种情况可以领取"},
					"pics":[{"url":"https://i0.hdslb.com/orig1.png"},{"url":"https://i0.hdslb.com/orig2.png"}]
				}}}
			}
		}
	}]}}`)
	posts, err := parseSpaceFeed(feed)
	if err != nil || len(posts) != 1 {
		t.Fatalf("parseSpaceFeed: %v %+v", err, posts)
	}
	p := posts[0]
	if p.Kind != postKindForward || !p.Ready {
		t.Fatalf("unexpected forward post: %+v", p)
	}
	if len(p.Images) != 0 {
		t.Fatalf("forward post should not re-dump original images: %+v", p.Images)
	}
	if strings.Contains(p.Text, "转发自 @") || strings.Contains(p.Text, "30%以上税率") {
		t.Fatalf("forward text should only keep forwarding comment: %s", p.Text)
	}
	c := buildCard("呆咪", true, p, post{})
	if c.Template != "indigo" || c.Title != "🔁 呆咪 转发了动态" {
		t.Fatalf("header: %+v", c)
	}
	if strings.Contains(c.Body, "**由于个人养老金") {
		t.Fatalf("long multi-sentence opening paragraph must not be falsely bolded: %s", c.Body)
	}
	for _, want := range []string{"**转发内容：**", "👤 史诗级韭菜 的图文", "**今天应该是最后一天认购个人养老金**"} {
		if !strings.Contains(c.Quote, want) {
			t.Fatalf("quote missing %q: %s", want, c.Quote)
		}
	}
	if strings.Contains(c.Quote, "30%以上税率") {
		t.Fatalf("quote with clear title should stay concise: %s", c.Quote)
	}
	if len(c.Actions) != 2 || c.Actions[0].Label != "查看动态" || c.Actions[1].Label != "查看原动态" || c.Actions[1].URL != "https://www.bilibili.com/opus/1289999999999999999" {
		t.Fatalf("expected two buttons: %+v", c.Actions)
	}
	payload := cardPayload(c, nil)
	raw, _ := json.Marshal(payload)
	s := string(raw)
	if !strings.Contains(s, "查看原动态") || !strings.Contains(s, "转发内容：") {
		t.Fatalf("cardPayload missing quote or button: %s", s)
	}

	// 编辑转发动态：标题为「编辑了转发动态」，只 diff 转发评语，保留原动态引用与双按钮。
	edited := p
	edited.Text += "\n\n但牢记，只有20%以上个人所得税的群体才有意义买。"
	ec := buildCard("呆咪", false, edited, p)
	if ec.Template != "yellow" || ec.Title != "✏️ 呆咪 编辑了转发动态" {
		t.Fatalf("edit forward header: %+v", ec)
	}
	if !strings.Contains(ec.Body, "<font color='green'>**但牢记，只有20%以上个人所得税的群体才有意义买。**</font>") {
		t.Fatalf("edit forward diff not bold highlighted: %s", ec.Body)
	}
	if !strings.Contains(ec.Quote, "**今天应该是最后一天认购个人养老金**") || len(ec.Actions) != 2 {
		t.Fatalf("edit forward should keep quote and two buttons: %+v", ec)
	}
}

func TestForwardOrigVideoAndChargingLinks(t *testing.T) {
	feed := []byte(`{"data":{"items":[{
		"id_str":"301",
		"type":"DYNAMIC_TYPE_FORWARD",
		"basic":{"jump_url":"//space.bilibili.com/123/dynamic"},
		"modules":{
			"module_author":{"name":"史诗级韭菜","pub_ts":1798695360},
			"module_dynamic":{"desc":{"text":"推荐看看这个视频"}}
		},
		"orig":{
			"id_str":"300",
			"type":"DYNAMIC_TYPE_AV",
			"basic":{"is_only_fans":true},
			"modules":{
				"module_author":{"name":"UP主"},
				"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{"title":"年度复盘","bvid":"BV1Fy2FzKEgq"}}}
			}
		}
	}]}}`)
	posts, err := parseSpaceFeed(feed)
	if err != nil || len(posts) != 1 {
		t.Fatalf("parseSpaceFeed: %v %+v", err, posts)
	}
	orig, ok := decodeOrig(posts[0].Orig)
	if !ok || orig.Kind != "充电专属视频" || orig.Link != "https://www.bilibili.com/video/BV1Fy2FzKEgq" || !orig.Charging {
		t.Fatalf("unexpected orig: %+v", orig)
	}
	c := buildCard("呆咪", true, posts[0], post{})
	if !strings.Contains(c.Quote, "👤 UP主 的充电专属视频") || !strings.Contains(c.Quote, "⚡ **【充电专属】年度复盘**") {
		t.Fatalf("unexpected charging video quote: %s", c.Quote)
	}
}

func TestRenderDiffMultilineBoldAndStrikethrough(t *testing.T) {
	oldText := "第一行不变\n旧内容甲\n\n旧内容乙\n最后一行不变"
	newText := "第一行不变\n新文案丙\n\n新文案丁\n最后一行不变"
	got := renderDiff(diffText(oldText, newText))
	for _, want := range []string{
		"<font color='red'>~~旧内容甲~~</font>",
		"<font color='red'>~~旧内容乙~~</font>",
		"<font color='green'>**新文案丙**</font>",
		"<font color='green'>**新文案丁**</font>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "**\n") || strings.Contains(got, "\n**") || strings.Contains(got, "~~\n") || strings.Contains(got, "\n~~") {
		t.Fatalf("markdown markers must not span newlines: %q", got)
	}
}

func TestSmartSplitLead(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		wantLead string
	}{
		{
			name:     "short title bolded",
			text:     "今天应该是最后一天认购个人养老金\n\n每年最多1.2万额度",
			wantLead: "今天应该是最后一天认购个人养老金",
		},
		{
			name:     "short title with trailing exclamation bolded",
			text:     "持仓更新！\n\n今天微调了仓位",
			wantLead: "持仓更新！",
		},
		{
			name:     "long multi-sentence paragraph not bolded",
			text:     "由于个人养老金新增了重疾和失去劳动能力的条款。所以这同时拥有变成了大约7折现金价值的重疾险和意外伤害险的功能。加上退休时候还本金的两全给付的功能。\n\n所以我觉得没那么糟糕。",
			wantLead: "",
		},
		{
			name:     "medium multi-sentence paragraph not bolded",
			text:     "第一句结束了。第二句紧跟着。\n\n第二段正文",
			wantLead: "",
		},
		{
			name:     "over 45 runes single line not bolded",
			text:     "这是一段超过四十五个汉字的非常非常非常非常非常非常非常非常非常非常非常非常长的开场白文字内容\n\n第二段正文",
			wantLead: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lead, _ := splitLead(tc.text)
			if lead != tc.wantLead {
				t.Fatalf("splitLead(%q) = %q, want %q", tc.text, lead, tc.wantLead)
			}
		})
	}
}

func TestLegacyForwardPostUpgradeBackfillNoFalsePositive(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer func() { logClose(st.Close()) }()

	now := time.Unix(1798695400, 0)
	legacyPost := post{
		ID:      "1290000000000000001",
		Author:  "史诗级韭菜",
		PubTS:   1798695360,
		Summary: "转发评语第一行",
		Text:    "转发评语第一行\n\n转发自 @史诗级韭菜：原动态标题\n原动态长正文",
		Images:  []string{"https://i0.hdslb.com/orig.png"},
		Kind:    postKindForward,
		Jump:    "https://www.bilibili.com/opus/1290000000000000001",
		Ready:   true,
	}
	legacyHash := fingerprint(legacyPost)
	if err := st.Save(row{
		post:         legacyPost,
		Hash:         legacyHash,
		NotifiedHash: legacyHash,
		Delivered:    true,
		DetailAt:     now.Add(-10 * time.Minute),
		PinChecked:   now.Add(-10 * time.Minute),
	}); err != nil {
		t.Fatalf("save legacy: %v", err)
	}

	newItem := post{
		ID:      "1290000000000000001",
		Author:  "史诗级韭菜",
		PubTS:   1798695360,
		Summary: "转发评语第一行",
		Text:    "转发评语第一行",
		Images:  nil,
		Kind:    postKindForward,
		Orig:    encodeOrig(&origPost{ID: "999", Author: "史诗级韭菜", Kind: "图文", Title: "原动态标题", Link: "https://www.bilibili.com/opus/999"}),
		Jump:    "https://www.bilibili.com/opus/1290000000000000001",
		Ready:   true,
	}

	a := &app{
		Config: Config{Root: dir, DetailRefreshCount: 3, DetailRefreshEvery: 3 * time.Minute, PinCheckCount: 3},
		Store:  st,
		Source: &stubSource{},
		Now:    func() time.Time { return now },
	}
	if _, err := a.syncOne(context.Background(), newItem, 0, false); err != nil {
		t.Fatalf("syncOne unedited legacy forward: %v", err)
	}
	jobs, err := st.Jobs()
	if err != nil {
		t.Fatalf("Jobs: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("upgrading legacy forward post must not trigger false-positive edit: %+v", jobs)
	}
	got, ok, err := st.Get(newItem.ID)
	if err != nil || !ok || got.Orig != newItem.Orig || got.Text != "转发评语第一行" || len(got.Images) != 0 {
		t.Fatalf("migrated row mismatch: ok=%v err=%v row=%+v", ok, err, got)
	}
}

type stubSource struct{}

func (stubSource) List(context.Context, int64) ([]post, error)  { return nil, nil }
func (stubSource) Detail(context.Context, string) (post, error) { return post{}, nil }
func (stubSource) Pin(context.Context, int, string) (pinInfo, bool, error) {
	return pinInfo{}, false, nil
}
