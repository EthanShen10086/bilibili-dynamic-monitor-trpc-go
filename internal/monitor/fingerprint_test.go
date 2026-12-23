package monitor

import "testing"

func TestFingerprintIgnoresRelativePubLabel(t *testing.T) {
	base := post{
		Text:   "【直播回放】每周聊聊天 2026年12月20日19点场",
		PubTS:  1797775958,
		Images: []string{"https://i0.hdslb.com/bfs/archive/cover.jpg"},
	}
	a := base
	a.PubLabel = "1小时前"
	b := base
	b.PubLabel = "2小时前"
	if fingerprint(a) != fingerprint(b) {
		t.Fatalf("relative label must not affect fingerprint")
	}
}

func TestFingerprintUsesAbsolutePubLabelWithoutTimestamp(t *testing.T) {
	a := post{Text: "标题", PubLabel: "2026年12月20日 19:32", Images: []string{"https://i.example/a.jpg"}}
	b := post{Text: "标题", PubLabel: "1小时前", Images: []string{"https://i.example/a.jpg"}}
	if fingerprint(a) == fingerprint(b) {
		t.Fatal("absolute label should matter when pub_ts is missing")
	}
}

func TestListSummaryUnchangedIgnoresListBodyMismatch(t *testing.T) {
	known := row{post: post{Summary: "标题", Text: "标题\n\n详情正文"}, NotifiedHash: "x", Hash: "x"}
	item := post{Summary: "标题", Text: "标题"}
	if !listSummaryUnchanged(true, known, item) {
		t.Fatal("summary stable should be unchanged")
	}
	known.NotifiedHash = ""
	if listSummaryUnchanged(true, known, item) {
		t.Fatal("needs notified hash")
	}
}

func TestContentChangedDetectsBodyAndImages(t *testing.T) {
	base := post{
		Text:   "标题\n\n正文",
		PubTS:  1,
		Images: []string{"https://i.example/a.jpg"},
	}
	relabeled := base
	relabeled.PubLabel = "2小时前"
	if contentChanged(base, relabeled) {
		t.Fatal("pub label only")
	}
	body := base
	body.Text = "标题\n\n新正文"
	if !contentChanged(base, body) {
		t.Fatal("body change")
	}
	img := base
	img.Images = []string{"https://i.example/b.jpg"}
	if !contentChanged(base, img) {
		t.Fatal("image change")
	}
}
