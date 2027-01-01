package monitor

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type smokeHarness struct {
	mu       sync.Mutex
	payloads []map[string]any
	rawTexts []string
	uploads  int
	feishu   feishu
	server   *httptest.Server
}

func newSmokeHarness(t *testing.T, extra func(mux *http.ServeMux)) *smokeHarness {
	t.Helper()
	h := &smokeHarness{}
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{\"code\":0,\"tenant_access_token\":\"smoke-tok\",\"expire\":7200}"))
	})
	mux.HandleFunc("/open-apis/im/v1/images", func(w http.ResponseWriter, _ *http.Request) {
		h.mu.Lock()
		h.uploads++
		n := h.uploads
		h.mu.Unlock()
		_, _ = w.Write([]byte("{\"code\":0,\"data\":{\"image_key\":\"img_smoke_" + string(rune('0'+n)) + "\"}}"))
	})
	mux.HandleFunc("/hook", func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		raw, _ := json.Marshal(payload)
		plain := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\\u003c", "<"), "\\u003e", ">")
		h.mu.Lock()
		h.payloads = append(h.payloads, payload)
		h.rawTexts = append(h.rawTexts, plain)
		h.mu.Unlock()
		_, _ = w.Write([]byte("{\"code\":0}"))
	})
	if extra != nil {
		extra(mux)
	}
	h.server = httptest.NewServer(mux)
	t.Cleanup(h.server.Close)
	h.feishu = feishu{
		Webhook:   h.server.URL + "/hook",
		AppID:     "cli_smoke",
		AppSecret: "smoke-secret",
		API:       h.server.URL,
		HTTP:      h.server.Client(),
	}
	return h
}

func (h *smokeHarness) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.payloads = nil
	h.rawTexts = nil
}

func (h *smokeHarness) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.payloads)
}

func (h *smokeHarness) textAt(i int) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rawTexts[i]
}

func newSmokeApp(t *testing.T, src source, send sender, now time.Time) (*app, *store) {
	t.Helper()
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := Config{
		Mid:                322005137,
		DisplayName:        "呆咪",
		Webhook:            "http://127.0.0.1/smoke-hook",
		Root:               dir,
		DetailRefreshCount: 5,
	}
	a := &app{
		Config: cfg,
		Store:  st,
		Source: src,
		Send:   send,
		Now:    func() time.Time { return now },
	}
	return a, st
}

type smokeSource struct {
	mu      sync.Mutex
	posts   []post
	details map[string]post
	pins    map[string]*pinInfo
	listErr error
}

func (s *smokeSource) List(_ context.Context, _ int64) ([]post, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil {
		return nil, s.listErr
	}
	out := make([]post, len(s.posts))
	copy(out, s.posts)
	return out, nil
}

func (s *smokeSource) Detail(_ context.Context, id string) (post, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.details[id]; ok {
		return p, nil
	}
	for _, p := range s.posts {
		if p.ID == id {
			return p, nil
		}
	}
	return post{ID: id}, nil
}

func (s *smokeSource) Pin(_ context.Context, _ int, commentID string) (pinInfo, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info := s.pins[commentID]; info != nil {
		return *info, true, nil
	}
	return pinInfo{}, false, nil
}

type smokeTranscriptSpy struct {
	mu   sync.Mutex
	jobs []transcriptVideoJob
}

func (s *smokeTranscriptSpy) SubmitVideoJob(_ context.Context, req transcriptVideoJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, req)
	return nil
}

func TestSmoke_NormalDynamic_TextImagesAndTitleBolding(t *testing.T) {
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde, 0x00, 0x00, 0x00,
		0x0c, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0, 0x00, 0x00, 0x00,
		0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	h := newSmokeHarness(t, func(mux *http.ServeMux) {
		mux.HandleFunc("/img/1.png", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		})
	})
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	src := &smokeSource{
		posts: []post{{ID: "100", Author: "史诗级韭菜", PubTS: base.Add(-time.Hour).Unix(), Text: "seed", Ready: true}},
	}
	a, st := newSmokeApp(t, src, h.feishu, base)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.reset()

	shortLead := post{
		ID:     "101",
		Author: "史诗级韭菜",
		PubTS:  base.Add(time.Minute).Unix(),
		Text:   "女朋友给我送了个奶蛙\n\n这就是抽象一代的思维吗",
		Images: []string{h.server.URL + "/img/1.png"},
		Ready:  true,
	}
	longPara := post{
		ID:     "102",
		Author: "史诗级韭菜",
		PubTS:  base.Add(2 * time.Minute).Unix(),
		Text:   "这是一段超过四十五个字的普通长首段正文内容，用来确认不会被错误地当作短标题加粗显示在卡片顶部。\n\n第二段正文继续说明。",
		Ready:  true,
	}
	src.posts = []post{longPara, shortLead, src.posts[0]}
	a.Now = func() time.Time { return base.Add(3 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	if h.count() != 2 {
		t.Fatalf("want 2 Feishu cards, got %d", h.count())
	}
	shortText := h.textAt(0)
	if !strings.Contains(shortText, "**女朋友给我送了个奶蛙**") || !strings.Contains(shortText, "img_smoke_1") {
		t.Fatalf("short lead card missing bold title or image: %s", shortText)
	}
	longText := h.textAt(1)
	if strings.Contains(longText, "**这是一段超过四十五个字") {
		t.Fatalf("long paragraph should not be bolded as title: %s", longText)
	}
	got, ok, err := st.Get("101")
	if err != nil || !ok || !got.Delivered {
		t.Fatalf("expected opus 101 persisted as delivered: ok=%v err=%v row=%+v", ok, err, got)
	}
}

func TestSmoke_ForwardDynamic_NewAndEdited(t *testing.T) {
	h := newSmokeHarness(t, nil)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

	rawForwardFeed := []byte("{\"code\":0,\"data\":{\"items\":[{\"id_str\":\"1288199000000000001\",\"type\":\"DYNAMIC_TYPE_FORWARD\",\"basic\":{\"comment_type\":17,\"comment_id_str\":\"1288199000000000001\"},\"modules\":{\"module_author\":{\"name\":\"史诗级韭菜\",\"pub_ts\":1798769400},\"module_dynamic\":{\"desc\":{\"text\":\"当时给我印象最深的一个标题，就是“悟道景气投资就是价值投资”，给我听懵了\"}}},\"orig\":{\"id_str\":\"1288100000000000009\",\"type\":\"DYNAMIC_TYPE_DRAW\",\"basic\":{\"jump_url\":\"//www.bilibili.com/opus/1288100000000000009\"},\"modules\":{\"module_author\":{\"name\":\"原博主A\"},\"module_dynamic\":{\"major\":{\"type\":\"MAJOR_TYPE_OPUS\",\"opus\":{\"title\":\"景气投资复盘\",\"summary\":{\"text\":\"高波动阶段需要控制仓位\"}}}}}}},{\"id_str\":\"1288199000000000002\",\"type\":\"DYNAMIC_TYPE_FORWARD\",\"basic\":{\"comment_type\":17,\"comment_id_str\":\"1288199000000000002\"},\"modules\":{\"module_author\":{\"name\":\"史诗级韭菜\",\"pub_ts\":1798769500},\"module_dynamic\":{\"desc\":{\"text\":\"转发了一条已删除原动态\"}}},\"orig\":{\"id_str\":\"1288100000000000010\",\"type\":\"DYNAMIC_TYPE_NONE\",\"modules\":{\"module_dynamic\":{\"major\":{\"type\":\"MAJOR_TYPE_NONE\",\"none\":{\"tips\":\"源动态已被作者删除\"}}}}}}]}}")
	parsed, err := parseSpaceFeed(rawForwardFeed)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("parseSpaceFeed forward fixture failed: len=%d err=%v", len(parsed), err)
	}
	if parsed[0].Kind != postKindForward || parsed[0].Orig == "" || !parsed[0].Ready {
		t.Fatalf("parsed forward[0] invalid: %+v", parsed[0])
	}
	if parsed[1].Kind != postKindForward || !strings.Contains(parsed[1].Orig, "源动态已被作者删除") {
		t.Fatalf("parsed deleted-orig forward[1] should keep none tips: %+v", parsed[1])
	}

	src := &smokeSource{
		posts: []post{{ID: "90", Author: "史诗级韭菜", PubTS: base.Add(-time.Hour).Unix(), Text: "seed", Ready: true}},
	}
	a, _ := newSmokeApp(t, src, h.feishu, base)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.reset()

	src.posts = []post{parsed[0], src.posts[0]}
	a.Now = func() time.Time { return base.Add(2 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.count() != 1 {
		t.Fatalf("want 1 forward card, got %d", h.count())
	}
	cardNew := h.textAt(0)
	for _, want := range []string{"\"template\":\"indigo\"", "🔁 呆咪 转发了动态", "**转发内容：**", "原博主A", "景气投资复盘", "\"tag\":\"hr\"", "查看动态", "查看原动态"} {
		if !strings.Contains(cardNew, want) {
			t.Fatalf("new forward card missing %q: %s", want, cardNew)
		}
	}

	edited := parsed[0]
	edited.Text = "当时给我印象最深的一个标题，就是“悟道景气投资就是价值投资”，补充一句复盘"
	src.posts = []post{edited, src.posts[1]}
	a.Now = func() time.Time { return base.Add(5 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.count() != 2 {
		t.Fatalf("want edited forward card, got %d", h.count())
	}
	cardEdit := h.textAt(1)
	for _, want := range []string{"\"template\":\"yellow\"", "✏️ 呆咪 编辑了转发动态", "<font color='green'>", "**转发内容：**", "查看原动态"} {
		if !strings.Contains(cardEdit, want) {
			t.Fatalf("edited forward card missing %q: %s", want, cardEdit)
		}
	}
}

func TestSmoke_VideoDynamic_AndTranscriptTRPC(t *testing.T) {
	h := newSmokeHarness(t, nil)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	src := &smokeSource{
		posts: []post{{ID: "200", Author: "史诗级韭菜", PubTS: base.Add(-time.Hour).Unix(), Text: "seed", Ready: true}},
	}
	a, _ := newSmokeApp(t, src, h.feishu, base)
	spy := &smokeTranscriptSpy{}
	a.Transcript = spy
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.reset()

	vid := post{
		ID:       "201",
		Author:   "史诗级韭菜",
		PubTS:    base.Add(time.Minute).Unix(),
		Text:     "第1346日投资记录\n\n新年复盘视频",
		Video:    true,
		Bvid:     "BV1smokeTest99",
		Duration: 925,
		Jump:     "https://www.bilibili.com/video/BV1smokeTest99",
		Ready:    true,
	}
	src.posts = []post{vid, src.posts[0]}
	a.Now = func() time.Time { return base.Add(2 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.count() != 1 {
		t.Fatalf("want 1 video card, got %d", h.count())
	}
	text := h.textAt(0)
	for _, want := range []string{"\"template\":\"blue\"", "📢 呆咪 发布了新视频", "视频时长：15:25", "点击观看", "BV1smokeTest99"} {
		if !strings.Contains(text, want) {
			t.Fatalf("video card missing %q: %s", want, text)
		}
	}
	if len(spy.jobs) != 1 || spy.jobs[0].BVID != "BV1smokeTest99" {
		t.Fatalf("expected tRPC transcript submission for BV1smokeTest99, got %+v", spy.jobs)
	}
}

func TestSmoke_DynamicEdit_DiffHighlight(t *testing.T) {
	h := newSmokeHarness(t, nil)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	src := &smokeSource{
		posts: []post{{ID: "300", Author: "史诗级韭菜", PubTS: base.Add(-time.Hour).Unix(), Text: "seed", Ready: true}},
	}
	a, _ := newSmokeApp(t, src, h.feishu, base)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.reset()

	p1 := post{ID: "301", Author: "史诗级韭菜", PubTS: base.Add(time.Minute).Unix(), Text: "短标题\n\n原始正文内容", Ready: true}
	src.posts = []post{p1, src.posts[0]}
	a.Now = func() time.Time { return base.Add(2 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	p2 := p1
	p2.Text = "短标题\n\n修改后的正文内容"
	src.posts = []post{p2, src.posts[1]}
	a.Now = func() time.Time { return base.Add(4 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.count() != 2 {
		t.Fatalf("want 2 cards (new + edit), got %d", h.count())
	}
	editText := h.textAt(1)
	for _, want := range []string{"\"template\":\"yellow\"", "✏️ 呆咪 编辑了动态", "**短标题**", "<font color='green'>**", "<font color='red'>~~"} {
		if !strings.Contains(editText, want) {
			t.Fatalf("edit card missing %q: %s", want, editText)
		}
	}
}

func TestSmoke_PinnedComment_NewAndEditedCard(t *testing.T) {
	h := newSmokeHarness(t, nil)
	base := time.Date(2027, 1, 1, 3, 34, 0, 0, time.UTC)
	src := &smokeSource{
		posts: []post{{ID: "400", Author: "史诗级韭菜", PubTS: base.Add(-time.Hour).Unix(), Text: "seed", Ready: true}},
		pins:  map[string]*pinInfo{},
	}
	a, _ := newSmokeApp(t, src, h.feishu, base)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.reset()

	parent := post{
		ID:          "401",
		Author:      "史诗级韭菜",
		PubTS:       base.Unix(),
		Text:        "女朋友给我送了个奶蛙\n\n这就是抽象一代的思维吗，越看越像个元旦限定版奶蛋",
		CommentType: 11,
		CommentID:   "cid-401",
		Ready:       true,
	}
	src.posts = []post{parent, src.posts[0]}
	a.Now = func() time.Time { return base.Add(time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	src.pins["cid-401"] = &pinInfo{
		RPID:    "pin-1",
		User:    "史诗级韭菜",
		Text:    "不对，这个是奶蛋[灵魂出窍]",
		Likes:   2,
		Replies: 0,
		At:      base.Add(11 * time.Minute).Unix(),
	}
	a.Now = func() time.Time { return base.Add(12 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.count() != 2 {
		t.Fatalf("want new dynamic + pin card, got %d", h.count())
	}
	pin1 := h.textAt(1)
	for _, want := range []string{
		"\"template\":\"orange\"",
		"📌 呆咪 的动态有新置顶评论",
		"不对，这个是奶蛋[灵魂出窍]",
		"👤 史诗级韭菜 · 👍 2",
		"\"tag\":\"hr\"",
		"**所属动态：**",
		"**女朋友给我送了个奶蛙**",
		"这就是抽象一代的思维吗",
		"🕐 原动态发布：2027-01-01 11:34",
		"🕐 评论时间：2027-01-01 11:45",
	} {
		if !strings.Contains(pin1, want) {
			t.Fatalf("pin card 1 missing %q: %s", want, pin1)
		}
	}
	if strings.Contains(pin1, "💬 0") {
		t.Fatalf("pin card 1 should omit zero reply count: %s", pin1)
	}

	src.pins["cid-401"] = &pinInfo{
		RPID:    "pin-2",
		User:    "史诗级韭菜",
		Text:    "更新置顶：其实是元旦蛋糕",
		Likes:   15,
		Replies: 3,
		At:      base.Add(20 * time.Minute).Unix(),
	}
	a.Now = func() time.Time { return base.Add(21 * time.Minute) }
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.count() != 3 {
		t.Fatalf("want updated pin card, got %d", h.count())
	}
	pin2 := h.textAt(2)
	for _, want := range []string{"更新置顶：其实是元旦蛋糕", "👍 15 · 💬 3", "**所属动态：**"} {
		if !strings.Contains(pin2, want) {
			t.Fatalf("pin card 2 missing %q: %s", want, pin2)
		}
	}
}

func TestSmoke_AnonymousFirst_SessdataFallback_AndCircuitBreaker(t *testing.T) {
	h := newSmokeHarness(t, nil)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	anon := &smokeSource{
		posts: []post{{ID: "500", Author: "史诗级韭菜", PubTS: base.Add(-time.Hour).Unix(), Text: "seed", Ready: true}},
	}
	auth := &smokeSource{
		posts: []post{
			{ID: "501", Author: "史诗级韭菜", PubTS: base.Add(time.Minute).Unix(), Text: "兜底拉回的新动态", Ready: true},
			anon.posts[0],
		},
	}
	now := base
	checkCookie := func(context.Context) (cookieInfoResult, error) { return cookieInfoResult{Code: 0}, nil }
	mgr := newAuthFallbackManager(auth, checkCookie, func() time.Time { return now }, nil)
	a, _ := newSmokeApp(t, anon, h.feishu, now)
	a.Now = func() time.Time { return now }
	a.AuthFallback = mgr

	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.reset()

	anon.listErr = &biliError{Code: 0, Kind: "empty_feed", Text: "动态列表是空的", Retry: true}
	now = base.Add(1 * time.Minute)
	if err := a.Poll(context.Background()); err == nil {
		t.Fatal("first anonymous empty_feed (<2 streak and <150s) should not trigger fallback")
	}

	now = base.Add(2 * time.Minute)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("second anonymous empty_feed should trigger SESSDATA fallback and succeed: %v", err)
	}
	if h.count() != 1 || !strings.Contains(h.textAt(0), "兜底拉回的新动态") {
		t.Fatalf("expected fallback card delivered, count=%d", h.count())
	}

	auth.listErr = &biliError{Code: -101, Text: "账号未登录", Retry: false}
	now = base.Add(10 * time.Minute)
	_ = a.Poll(context.Background())
	now = base.Add(11 * time.Minute)
	_ = a.Poll(context.Background())
	if mgr.Status() != SessDataStatusExpired {
		t.Fatalf("expected -101 to trip expired circuit breaker, status=%d", mgr.Status())
	}

	anon.listErr = nil
	anon.posts = append([]post{{ID: "502", Author: "史诗级韭菜", PubTS: now.Unix(), Text: "熔断后匿名恢复", Ready: true}}, anon.posts...)
	now = base.Add(12 * time.Minute)
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("anonymous polling should continue working while auth circuit is open: %v", err)
	}
	if h.count() != 2 || !strings.Contains(h.textAt(1), "熔断后匿名恢复") {
		t.Fatalf("expected anonymous recovery card, count=%d", h.count())
	}
}

func TestSmoke_CookieAutoRefresh_AndAtomicEnvSync(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	primaryEnv := filepath.Join(dir, "monitor.env")
	syncEnv := filepath.Join(dir, "transcript.env")
	if err := os.WriteFile(primaryEnv, []byte("# keep comment\nBILIBILI_SESSDATA=old_sess\nBILIBILI_BILI_JCT=old_jct\nBILIBILI_REFRESH_TOKEN=old_rt\nOTHER=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(syncEnv, []byte("# transcript\nBILIBILI_SESSDATA=old_sess\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var confirmed bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/correspond/1/"):
			_, _ = w.Write([]byte("<html><div id=\"1-name\">csrf_smoke_123</div></html>"))
		case r.URL.Path == "/x/passport-login/web/cookie/refresh":
			http.SetCookie(w, &http.Cookie{Name: "SESSDATA", Value: "new_sess_smoke"})
			http.SetCookie(w, &http.Cookie{Name: "bili_jct", Value: "new_jct_smoke"})
			_, _ = w.Write([]byte("{\"code\":0,\"data\":{\"refresh_token\":\"new_rt_smoke\"}}"))
		case r.URL.Path == "/x/passport-login/web/confirm/refresh":
			confirmed = true
			_, _ = w.Write([]byte("{\"code\":0}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &biliClient{HTTP: srv.Client(), NoRiskRetry: true}
	r := newCookieRefresher(client, primaryEnv, syncEnv, "old_jct", "old_rt", func() time.Time {
		return time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	}, nil)
	r.webBaseURL = srv.URL
	r.passportBaseURL = srv.URL
	r.pubKey = &priv.PublicKey

	outcome, err := r.Refresh(context.Background(), 1798769400000)
	if err != nil || outcome != "ok" || !confirmed {
		t.Fatalf("Refresh failed: outcome=%q confirmed=%v err=%v", outcome, confirmed, err)
	}
	gotPrimary, err := os.ReadFile(primaryEnv)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# keep comment", "BILIBILI_SESSDATA=new_sess_smoke", "BILIBILI_BILI_JCT=new_jct_smoke", "BILIBILI_REFRESH_TOKEN=new_rt_smoke", "OTHER=1"} {
		if !strings.Contains(string(gotPrimary), want) {
			t.Fatalf("primary env missing %q:\n%s", want, string(gotPrimary))
		}
	}
	gotSync, err := os.ReadFile(syncEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotSync), "BILIBILI_SESSDATA=new_sess_smoke") {
		t.Fatalf("sync env not updated:\n%s", string(gotSync))
	}
	info, err := os.Stat(primaryEnv)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode on primary env, got %v err=%v", info.Mode().Perm(), err)
	}
}

func TestSmoke_OutboxAsyncDeliveryAndSLI(t *testing.T) {
	h := newSmokeHarness(t, nil)
	base := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	src := &smokeSource{
		posts: []post{{ID: "9500", Author: "史诗级韭菜", PubTS: base.Add(-48 * time.Hour).Unix(), Text: "seed", Ready: true}},
	}
	a, _ := newSmokeApp(t, src, h.feishu, base)
	spy := newSLIMetricsSpy()
	a.setMetrics(spy)
	a.AsyncDelivery = true
	a.OutboxPollInterval = 15 * time.Millisecond

	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	src.posts = []post{
		{ID: "9501", Author: "史诗级韭菜", PubTS: base.Add(time.Minute).Unix(), Text: "outbox async smoke", Ready: true},
		src.posts[0],
	}
	a.Now = func() time.Time { return base.Add(2 * time.Minute) }

	workerCtx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.runOutboxWorker(workerCtx)
	}()
	defer func() {
		cancel()
		wg.Wait()
	}()

	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		spy.mu.Lock()
		del := spy.delivery["new:delivered"]
		spy.mu.Unlock()
		if h.count() == 1 && del == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if h.count() != 1 {
		t.Fatalf("expected 1 async delivered card, got %d", h.count())
	}
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if spy.delivery["new:delivered"] != 1 {
		t.Fatalf("expected delivery_total{new,delivered}=1, got %+v", spy.delivery)
	}
	if spy.polls["anonymous:ok"] < 2 {
		t.Fatalf("expected poll_total{anonymous,ok}>=2, got %+v", spy.polls)
	}
}
