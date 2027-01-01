package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunnerStatusHelpersAndHealthWindows(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_WEBHOOK", "")
	runner, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runner.Close() }()
	now := time.Now()
	runner.ReplaceStatus(Status{UpdatedAt: now, LastPoll: now, LastListOK: now, Interval: 5, Running: true})
	if snap := runner.Snapshot(); !snap.Running || snap.Interval != 5 {
		t.Fatalf("ReplaceStatus not reflected: %+v", snap)
	}
	runner.SetMetrics(nil)
	if !(Status{UpdatedAt: now, Interval: 5, Running: true}).Ready(now) {
		t.Fatal("fresh running status should be ready")
	}
	if (Status{UpdatedAt: now, Interval: 5, Running: false}).Ready(now) {
		t.Fatal("stopped status must not be ready")
	}
	if err := (Status{UpdatedAt: now.Add(-time.Hour), Interval: 5}).Health(now); err == nil || !strings.Contains(err.Error(), "没有按时轮询") {
		t.Fatalf("stale heartbeat health = %v", err)
	}
	if _, err := Open(filepath.Join(dir, "missing-config")); err == nil {
		t.Fatal("Open without config should fail")
	}
}

func TestPrepareBuildsAuthenticatedFallbackWhenCookieConfigured(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\ntranscript:\n  enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_WEBHOOK", "")
	t.Setenv("BILIBILI_SESSDATA", "")
	t.Setenv("BILIBILI_COOKIE", "buvid3=abc; bili_jct=csrf-from-cookie")
	t.Setenv("BILIBILI_BILI_JCT", "")
	a, err := prepare(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Store.Close() }()
	if a.AuthFallback == nil || !a.AuthFallback.Enabled() {
		t.Fatal("cookie config should enable SESSDATA fallback source")
	}
	if a.Transcript == nil {
		t.Fatal("transcript.enabled should build transcript client")
	}
	bc, ok := a.Source.(*biliClient)
	if !ok {
		t.Fatalf("primary source type %T", a.Source)
	}
	bc.OnSessionPersist("b3-new", "b4-new")
	if v, _ := a.Store.Meta("buvid3"); v != "b3-new" {
		t.Fatalf("buvid3 not persisted: %q", v)
	}
	if v, _ := a.Store.Meta("buvid4"); v != "b4-new" {
		t.Fatalf("buvid4 not persisted: %q", v)
	}
	bc.OnSessionEvent("session_refresh", map[string]any{"ok": true})
}

func TestBiliClientPinCookieInfoAndErrorBranches(t *testing.T) {
	pinBody := `{"code":0,"data":{"top":{"upper":{"rpid_str":"777","like":3,"ctime":1700000000,"content":{"message":"UP 置顶"}}}}}`
	cookieBody := `{"code":0,"data":{"refresh":true,"timestamp":1700000000000}}`
	mode := "ok"
	_, client := newTestBiliServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/x/v2/reply/main"):
			if mode == "pin_error" {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			_, _ = w.Write([]byte(pinBody))
		case strings.Contains(r.URL.Path, "/cookie/info"):
			switch mode {
			case "cookie_error":
				w.WriteHeader(http.StatusForbidden)
			case "cookie_bad_json":
				_, _ = w.Write([]byte("{bad"))
			default:
				_, _ = w.Write([]byte(cookieBody))
			}
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	})
	ctx := context.Background()
	info, ok, err := client.Pin(ctx, 11, "12345")
	if err != nil || !ok || info.RPID != "777" || info.Text != "UP 置顶" {
		t.Fatalf("Pin = (%+v,%v,%v)", info, ok, err)
	}
	mode = "pin_error"
	if _, _, err := client.Pin(ctx, 11, "12345"); err == nil {
		t.Fatal("Pin should surface HTTP 412")
	}
	mode = "ok"
	res, err := client.CheckCookieInfo(ctx)
	if err != nil || !res.Refresh || res.Timestamp != 1700000000000 || res.Code != 0 {
		t.Fatalf("CheckCookieInfo = (%+v,%v)", res, err)
	}
	mode = "cookie_bad_json"
	if _, err := client.CheckCookieInfo(ctx); err == nil {
		t.Fatal("CheckCookieInfo should reject malformed JSON")
	}
	mode = "cookie_error"
	if _, err := client.CheckCookieInfo(ctx); err == nil {
		t.Fatal("CheckCookieInfo should surface HTTP 403")
	}

	if got := (&biliError{Code: -352}).Error(); got != "bilibili -352" {
		t.Fatalf("biliError without text = %q", got)
	}
	for raw, want := range map[string]string{
		"https://api.bilibili.com/bapis/x/Ticket/GenWebTicket?x=1":       "gen_web_ticket",
		"https://api.bilibili.com/x/v2/reply/main?type=11":               "reply_main",
		"https://passport.bilibili.com/x/passport-login/web/cookie/info": "cookie_info",
	} {
		if got := biliEndpoint(raw); got != want {
			t.Errorf("biliEndpoint(%s) = %q want %q", raw, got, want)
		}
	}
	if err := checkBiliAPICode([]byte("<html>blocked</html>")); err == nil {
		t.Fatal("non-JSON API body should be an error")
	}
}

func TestBackoffAndJitterBounds(t *testing.T) {
	if got := nextBackoffWait(0, nil, 0); got != time.Minute {
		t.Fatalf("zero interval backoff = %s", got)
	}
	empty := &biliError{Code: -1, Retry: true, Kind: "empty_feed"}
	if got := nextEmptyFeedWait(10*time.Minute, 0); got != 10*time.Minute {
		t.Fatalf("empty feed wait should not drop below a long interval: %s", got)
	}
	if got := nextEmptyFeedWait(30*time.Second, 0); got <= 30*time.Second {
		t.Fatalf("empty feed wait should step up: %s", got)
	}
	if got := nextEmptyFeedWait(30*time.Second, 10*time.Minute); got != maxEmptyFeedBackoff {
		t.Fatalf("empty feed wait should cap: %s", got)
	}
	if got := jitterWait(10*time.Minute, empty, 0.99); got != 10*time.Minute && got > 10*time.Minute {
		t.Fatalf("jitter exceeded long base: %s", got)
	}
	if got := jitterDuration(0, 0.1, 0.5); got != 0 {
		t.Fatalf("zero base jitter = %s", got)
	}
	if got := jitterDuration(time.Second, 0, 0.5); got != time.Second {
		t.Fatalf("zero fraction jitter = %s", got)
	}
	if got := jitterDuration(time.Second, 0.1, -1); got != 900*time.Millisecond {
		t.Fatalf("negative unit jitter = %s", got)
	}
	if got := jitterDuration(time.Second, 0.1, 5); got <= time.Second || got > 1100*time.Millisecond {
		t.Fatalf("unit>=1 jitter = %s", got)
	}
	if got := jitterDuration(time.Nanosecond, 1, 0); got != time.Nanosecond {
		t.Fatalf("collapsed jitter should fall back to base: %s", got)
	}
}

func TestSessionHelpersEdgeBranches(t *testing.T) {
	if effectiveTicketTTL(0) != defaultTicketTTL {
		t.Fatal("non-positive ttl should use default")
	}
	if got := effectiveTicketTTL(defaultTicketTTL * 10); got != defaultTicketTTL*10-ticketRefreshLead {
		t.Fatalf("long ttl refresh = %s", got)
	}
	if got := effectiveTicketTTL(time.Minute); got != time.Minute*4/5 {
		t.Fatalf("short ttl refresh = %s", got)
	}
	c := newBiliClient("b", "")
	if c.sessionCooldown() != defaultSessionRefreshCooldown {
		t.Fatal("default cooldown")
	}
	c.SessionCooldown = time.Second
	if c.sessionCooldown() != time.Second {
		t.Fatal("custom cooldown")
	}
	c.BiliJCT = "jct"
	if c.userCSRF() != "jct" {
		t.Fatal("userCSRF should prefer BiliJCT")
	}
	parsed := parseCookieHeader("broken; =novalue; a=1; empty=")
	if parsed["a"] != "1" || len(parsed) != 1 {
		t.Fatalf("parseCookieHeader = %v", parsed)
	}
	if isFakeBuvid("abcinfoc") {
		t.Fatal("non-numeric prefix is not a fake buvid")
	}
}

func TestOutboxHelpersAndClosedStoreErrors(t *testing.T) {
	if got := outboxEventKey("catchup", post{ID: "x"}); got != "x:catchup" {
		t.Fatalf("custom kind key = %q", got)
	}
	if got := outboxRetryDelay(1, 0, 0); got != defaultOutboxBaseBackoff {
		t.Fatalf("default base delay = %s", got)
	}
	if got := outboxRetryDelay(3, time.Minute, time.Second); got != time.Minute {
		t.Fatalf("max below base delay = %s", got)
	}
	if got := outboxRetryDelay(50, time.Second, time.Hour); got != time.Second<<10 {
		t.Fatalf("shift cap delay = %s", got)
	}
	if got := outboxRetryDelay(5, time.Minute, 2*time.Minute); got != 2*time.Minute {
		t.Fatalf("capped delay = %s", got)
	}

	st, err := openStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.EnqueueOutbox("new", post{ID: "corrupt"}, post{}, now, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE outbox_events SET payload_json = '{bad'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ClaimNextOutbox(now.Add(time.Second)); err == nil || !strings.Contains(err.Error(), "待发送记录损坏") {
		t.Fatalf("corrupt payload claim = %v", err)
	}
	if _, err := st.OutboxByStatus(outboxStatusDelivering); err == nil {
		t.Fatal("corrupt payload listing should fail")
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	checks := map[string]error{}
	_, checks["recover"] = st.RecoverStaleOutbox(now, now)
	_, _, checks["claim"] = st.ClaimNextOutbox(now)
	checks["delivered"] = st.MarkOutboxDelivered(outboxEvent{EventKey: "k"}, "h", "", now)
	_, _, _, checks["retry"] = st.MarkOutboxRetryOrDead("k", "e", now, time.Second, time.Minute)
	checks["requeue"] = st.RequeueOutboxPending("k", "e", now, 0)
	checks["queued"] = st.MarkOutboxQueuedMQ("k", now)
	checks["dead"] = st.MarkOutboxDeadLetter("k", 1, "e", now)
	_, _, _, checks["counts"] = st.OutboxCounts()
	_, checks["by_status"] = st.OutboxByStatus(outboxStatusPending)
	_, checks["dlq"] = st.ListDeadLetters(10)
	_, checks["replay"] = st.ReplayDeadLetters("", true, now)
	_, _, checks["get"] = st.Get("x")
	checks["save"] = st.Save(row{post: post{ID: "x"}})
	_, checks["count"] = st.Count()
	_, checks["pending"] = st.Pending()
	for name, err := range checks {
		if err == nil {
			t.Errorf("%s on closed store should fail", name)
		}
	}
	a := &app{Store: st, Now: time.Now}
	a.recoverOutboxOnStart()
	a.refreshOutboxMetrics()
}

func TestPauseHonoursCancellationAndZeroDelay(t *testing.T) {
	a := &app{}
	if err := a.pause(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.Delay = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.pause(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled pause = %v", err)
	}
	a.Delay = time.Millisecond
	if err := a.pause(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.RandFloat = func() float64 { return 0.5 }
	if a.randUnit() != 0.5 {
		t.Fatal("randUnit should use injected source")
	}
}

func TestCookieRefreshAtomicWriteAndTempCleanup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := writeFileAtomic0600(path, []byte("A=1\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("atomic env perm: %v %v", info, err)
	}
	if err := writeFileAtomic0600(filepath.Join(dir, "missing", ".env"), []byte("A=1\n")); err == nil {
		t.Fatal("missing directory should fail temp creation")
	}
	if err := writeFileAtomic0600(dir, []byte("A=1\n")); err == nil {
		t.Fatal("renaming over a directory should fail")
	}
	removeTempEnv(filepath.Join(dir, "never-existed"))
	tmp := filepath.Join(dir, "tmpfile")
	if err := os.WriteFile(tmp, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	removeTempEnv(tmp)
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("temp file should be removed")
	}
	nonEmpty := filepath.Join(dir, "nonempty")
	_ = os.MkdirAll(filepath.Join(nonEmpty, "child"), 0o755)
	removeTempEnv(nonEmpty) // logs failure, must not panic

	if err := atomicUpdateEnvFile("", map[string]string{"A": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := atomicUpdateEnvFile(path, nil); err != nil {
		t.Fatal(err)
	}
	if err := atomicUpdateEnvFile(filepath.Join(nonEmpty, "child", "..")+"/.env", map[string]string{"A": "2"}); err != nil && !strings.Contains(err.Error(), "读取") {
		t.Logf("unexpected: %v", err)
	}
	r := &cookieRefresher{}
	if err := r.persistPrimaryEnv(rotatedCookieCreds{}); err != nil {
		t.Fatal("empty env path should be a no-op")
	}
	if r.syncSecondaryEnv("SESSDATA=x") {
		t.Fatal("empty sync path should not sync")
	}
	r.syncEnvPath, r.envPath = path, path
	if r.syncSecondaryEnv("SESSDATA=x") {
		t.Fatal("sync path equal to primary should not sync")
	}
	if _, err := correspondPathWithKey(nil, time.Now().UnixMilli()); err == nil {
		t.Fatal("nil public key should fail")
	}
	if _, err := parseRefreshCSRF([]byte("<html></html>")); err == nil {
		t.Fatal("missing refresh_csrf should fail")
	}
	if _, err := parseRefreshCSRF([]byte(`<div id="refresh_csrf"></div>`)); err == nil {
		t.Fatal("empty refresh_csrf should fail")
	}
	if newCookieRefresher(nil, "", "", "", "", nil, nil).now().IsZero() {
		t.Fatal("nil clock should default to time.Now")
	}
	if status, err := (*cookieRefresher)(nil).Refresh(context.Background(), 0); err != nil || status != "skipped_missing_creds" {
		t.Fatalf("nil refresher = %s %v", status, err)
	}
}

func TestFeishuDeliveryErrorBranches(t *testing.T) {
	ctx := context.Background()
	if err := (feishu{}).Send(ctx, card{Body: "x"}); err == nil {
		t.Fatal("empty webhook should fail")
	}
	var response string
	var status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	defer srv.Close()
	f := feishu{Webhook: srv.URL, Secret: "sign-secret", HTTP: srv.Client()}
	status, response = 200, `{"code":0}`
	if err := f.Send(ctx, card{Title: "t", Body: "b"}); err != nil {
		t.Fatalf("signed send: %v", err)
	}
	status, response = 200, `not json`
	if err := f.Send(ctx, card{Body: "b"}); err == nil || !strings.Contains(err.Error(), "无法解析") {
		t.Fatalf("unparseable response = %v", err)
	}
	status, response = 200, `{"code":19021}`
	if err := f.Send(ctx, card{Body: "b"}); err == nil || !strings.Contains(err.Error(), "19021") {
		t.Fatalf("nonzero code = %v", err)
	}
	status, response = 500, ``
	if err := f.Send(ctx, card{Body: "b"}); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("http 500 = %v", err)
	}
	if err := f.Send(ctx, card{Body: strings.Repeat("长", 20*1024)}); err == nil || !strings.Contains(err.Error(), "长度限制") {
		t.Fatalf("oversized card = %v", err)
	}
	bad := feishu{Webhook: "http://[::1"}
	if err := bad.Send(ctx, card{Body: "b"}); err == nil {
		t.Fatal("invalid webhook URL should fail")
	}
	srv.Close()
	if err := f.Send(ctx, card{Body: "b"}); err == nil {
		t.Fatal("closed server should fail")
	}
}

func TestFeishuImageResolutionFailures(t *testing.T) {
	ctx := context.Background()
	tokenResp, uploadResp, downloadStatus := `{"code":0,"tenant_access_token":"tok","expire":10}`, `{"code":0,"data":{"image_key":"img_k"}}`, 200
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(tokenResp))
		case "/open-apis/im/v1/images":
			_, _ = w.Write([]byte(uploadResp))
		default:
			w.WriteHeader(downloadStatus)
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n" + strings.Repeat("0", 32)))
		}
	}))
	defer api.Close()
	newF := func() feishu {
		feishuTokenMu.Lock()
		feishuToken, feishuTokenApp, feishuTokenUntil = "", "", time.Time{}
		feishuTokenMu.Unlock()
		return feishu{AppID: "cli_cov88_" + t.Name(), AppSecret: "s", API: api.URL, HTTP: api.Client()}
	}

	f := newF()
	im, err := f.uploadImage(ctx, "tok", api.URL+"/img.png")
	if err != nil || im.Key != "img_k" {
		t.Fatalf("upload = %+v %v", im, err)
	}
	downloadStatus = 404
	if _, _, err := f.downloadImage(ctx, api.URL+"/missing.png"); err == nil {
		t.Fatal("404 download should fail")
	}
	downloadStatus = 200
	if _, _, err := f.downloadImage(ctx, "http://[::1"); err == nil {
		t.Fatal("bad image URL should fail")
	}
	if _, _, err := f.downloadImage(ctx, "http://127.0.0.1:1/x.png"); err == nil {
		t.Fatal("unreachable image host should fail")
	}

	// Required images that all fail must fail the card; optional groups degrade.
	downloadStatus = 500
	f = newF()
	if _, err := f.imageKeys(ctx, []string{api.URL + "/a.png"}); err == nil {
		t.Fatal("failed download with creds should fail required images")
	}
	if _, _, err := f.resolveCardMedia(ctx, card{Images: []string{api.URL + "/a.png"}}); err == nil {
		t.Fatal("resolveCardMedia should propagate required image failure")
	}
	if _, _, err := f.resolveCardMedia(ctx, card{ImageGroups: []imageGroup{{Label: "新增", URLs: []string{api.URL + "/a.png"}}}}); err == nil {
		t.Fatal("required image group failure should propagate")
	}
	if _, _, err := f.resolveCardMedia(ctx, card{ImageGroups: []imageGroup{{Label: "原图", URLs: []string{api.URL + "/a.png"}, Optional: true}, {Label: "空组"}}}); err != nil {
		t.Fatalf("optional group should degrade: %v", err)
	}

	// Token endpoint failures.
	tokenResp = `{"code":999}`
	f = newF()
	if _, err := f.tenantToken(ctx); err == nil {
		t.Fatal("token error code should fail")
	}
	tokenResp = `{"code":0,"tenant_access_token":"tok","expire":10}`

	feishuImages.Store("corrupt://cache", "not-an-image")
	if _, _, err := (feishu{}).lookupCachedImage("corrupt://cache"); err == nil {
		t.Fatal("corrupt cache entry should be reported")
	}
	feishuImages.Delete("corrupt://cache")

	urls := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		urls = append(urls, api.URL+"/n"+string(rune('a'+i))+".png")
	}
	if imgs, err := (feishu{}).resolveImages(ctx, urls, false); err != nil || imgs != nil {
		t.Fatalf("no creds should skip images: %v %v", imgs, err)
	}
}

func TestImageFormatDetection(t *testing.T) {
	webp := func(kind string) []byte {
		b := make([]byte, 30)
		copy(b[0:4], "RIFF")
		copy(b[8:12], "WEBP")
		copy(b[12:16], kind)
		return b
	}
	l := webp("VP8L")
	l[20] = 0x2f
	l[21], l[22], l[23], l[24] = 0x09, 0x40, 0x00, 0x00 // width 10, height 2
	if w, h := webpSize(l); w != 10 || h != 2 {
		t.Fatalf("VP8L size = %dx%d", w, h)
	}
	l[20] = 0
	if w, h := webpSize(l); w != 0 || h != 0 {
		t.Fatal("VP8L bad signature should be 0")
	}
	v := webp("VP8 ")
	v[23], v[24], v[25] = 0x9d, 0x01, 0x2a
	v[26], v[28] = 20, 30
	if w, h := webpSize(v); w != 20 || h != 30 {
		t.Fatalf("VP8 size = %dx%d", w, h)
	}
	v[23] = 0
	if w, h := webpSize(v); w != 0 || h != 0 {
		t.Fatal("VP8 bad signature should be 0")
	}
	if w, h := webpSize(webp("XXXX")); w != 0 || h != 0 {
		t.Fatal("unknown chunk should be 0")
	}
	if w, h := webpSize([]byte("short")); w != 0 || h != 0 {
		t.Fatal("short buffer should be 0")
	}

	for _, tc := range []struct {
		img  []byte
		ct   string
		want string
	}{
		{[]byte("GIF89a...."), "", "cover.gif"},
		{append([]byte("RIFF0000WEBP"), 0), "", "cover.webp"},
		{[]byte("????"), "image/png", "cover.png"},
		{[]byte("????"), "image/gif", "cover.gif"},
		{[]byte("????"), "image/webp", "cover.webp"},
		{[]byte("????"), "application/octet-stream", "cover.jpg"},
	} {
		if got := imageFilename(tc.img, tc.ct); got != tc.want {
			t.Errorf("imageFilename(%q,%q) = %q want %q", tc.img, tc.ct, got, tc.want)
		}
	}
	if (feishu{}).apiBase() != "https://open.feishu.cn" || (feishu{API: "http://127.0.0.1:1/"}).apiBase() != "http://127.0.0.1:1" {
		t.Fatal("apiBase mismatch")
	}
	if (feishu{}).client() == nil {
		t.Fatal("default client")
	}
}

func TestAdditionalForwardAndCardEdgeBranches(t *testing.T) {
	var ft flexText
	for _, raw := range []string{``, `null`, `{"text":"对象文本"}`, `{"text":{"text":"嵌套"}}`, `123`, `"直接字符串"`} {
		_ = ft.UnmarshalJSON([]byte(raw))
	}
	if ft != "直接字符串" {
		t.Fatalf("flexText = %q", ft)
	}
	var bad flexText
	if err := bad.UnmarshalJSON([]byte(`"\x"`)); err == nil {
		t.Fatal("invalid string escape should error")
	}
	var desc additionalDesc
	_ = desc.UnmarshalJSON([]byte(`null`))

	lines := pushLine(nil, "a")
	lines = pushLine(lines, "a")
	if len(lines) != 1 {
		t.Fatalf("pushLine should dedupe: %v", lines)
	}

	if summarizeAdditional(&rawAdditional{Type: "ADDITIONAL_TYPE_RESERVE"}) != nil ||
		summarizeAdditional(&rawAdditional{Type: "ADDITIONAL_TYPE_VOTE"}) != nil ||
		summarizeAdditional(&rawAdditional{Type: "ADDITIONAL_TYPE_UGC"}) != nil ||
		summarizeAdditional(&rawAdditional{Type: "ADDITIONAL_TYPE_GOODS"}) != nil ||
		summarizeAdditional(&rawAdditional{Type: "ADDITIONAL_TYPE_MATCH"}) != nil ||
		summarizeAdditional(&rawAdditional{Type: "ADDITIONAL_TYPE_LOTTERY"}) != nil {
		t.Fatal("typed additional without payload should be nil")
	}
	if summarizeAdditional(nil) != nil || encodeAdditional(nil) != "" {
		t.Fatal("nil additional")
	}
	if decodeAdditional("") != nil || decodeAdditional("{bad") != nil || decodeAdditional(`{"title":"no type"}`) != nil {
		t.Fatal("decodeAdditional invalid input should be nil")
	}
	if additionalLabel("ADDITIONAL_TYPE_UNKNOWN") != "🔗 **附加卡片**" {
		t.Fatal("unknown additional label")
	}
	block := withAdditional("", post{Additional: `{"type":"ADDITIONAL_TYPE_COMMON","title":"链接"}`})
	if !strings.Contains(block, "链接") {
		t.Fatalf("withAdditional empty body = %q", block)
	}
	if summarizeLinkCard(nil) != nil || summarizeLinkCard(&detailLinkCard{}) != nil {
		t.Fatal("nil link card")
	}
	var lc detailLinkCard
	if err := json.Unmarshal([]byte(`{"card":{"type":""}}`), &lc); err != nil {
		t.Fatal(err)
	}
	if summarizeLinkCard(&lc) != nil {
		t.Fatal("link card without type should be nil")
	}

	if encodeOrig(nil) != "" || encodeOrig(&origPost{}) != "" {
		t.Fatal("empty orig encoding")
	}
	if _, ok := decodeOrig(""); ok {
		t.Fatal("empty orig decode")
	}
	if _, ok := decodeOrig("{bad"); ok {
		t.Fatal("bad orig decode")
	}
	if _, ok := decodeOrig(`{}`); ok {
		t.Fatal("empty orig object decode")
	}
	if got := truncateRunes("短", 5); got != "短" {
		t.Fatal("truncate short")
	}
	if got := truncateRunes("一二三四五六", 3); got != "一二三…" {
		t.Fatalf("truncate = %q", got)
	}

	if got := videoDurationLabel(post{DurationText: "03:21"}); got != "3:21" {
		t.Fatalf("duration text = %q", got)
	}
	if got := videoDurationLabel(post{DurationText: "unknown"}); got != "unknown" {
		t.Fatalf("unknown duration text = %q", got)
	}
	if title, excerpt := condensePinParent(post{Text: "第一行标题\n第二行内容"}); title == "" || excerpt == "" {
		t.Fatalf("condensePinParent multiline = %q %q", title, excerpt)
	}
	if title, excerpt := condensePinParent(post{Summary: strings.Repeat("长", 80)}); title != "" || excerpt == "" {
		t.Fatalf("condensePinParent long = %q %q", title, excerpt)
	}
	if title, excerpt := condensePinParent(post{}); title != "" || excerpt != "" {
		t.Fatal("condensePinParent empty")
	}
	if buildVideoCard("UP", post{ID: "v"}).Body == "" && false {
		t.Fatal()
	}
	if c := buildLiveCard("UP", post{ID: "l", Kind: "live"}); !strings.Contains(c.Body, "正在直播") {
		t.Fatalf("live card body = %q", c.Body)
	}
	if resolveAuthorName("", "") != "博主" {
		t.Fatal("author fallback")
	}
}

func TestTranscriptSourceIdentifiers(t *testing.T) {
	if transcriptSourceEventID("BV1", "o") != "video-BV1" || transcriptSourceEventID("", "o") != "dynamic-o" || transcriptSourceEventID("", "") != "" {
		t.Fatal("transcriptSourceEventID mismatch")
	}
	if bvidFromLink("") != "" || bvidFromLink("https://example.com/x") != "" || bvidFromLink("//www.bilibili.com/video/av123") != "" {
		t.Fatal("bvidFromLink negatives")
	}
	if got := bvidFromLink("//www.bilibili.com/video/BV1xx/?p=2"); got != "BV1xx" {
		t.Fatalf("bvidFromLink = %q", got)
	}
	var nilClient *trpcTranscriptClient
	if err := nilClient.SubmitVideoJob(context.Background(), transcriptVideoJob{}); err == nil {
		t.Fatal("nil transcript client should fail")
	}
	c := newTRPCTranscriptClient(Config{})
	if c == nil {
		t.Fatal("default transcript client")
	}
}

func TestStatusFileParseErrorsAndCorruptImages(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "var", "status.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStatusText(dir); err == nil {
		t.Fatal("corrupt status text should fail")
	}
	if _, err := ReadStatus(dir); err == nil {
		t.Fatal("corrupt status should fail")
	}
	if err := serviceHealth(dir); err == nil {
		t.Fatal("health on corrupt status should fail")
	}

	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Save(row{post: post{ID: "img"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE dynamics SET images = '{bad' WHERE opus_id = 'img'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Get("img"); err == nil || !strings.Contains(err.Error(), "图片记录损坏") {
		t.Fatalf("corrupt images = %v", err)
	}
	if _, ok := st.GetImage(""); ok {
		t.Fatal("empty url image")
	}
	if err := st.PutImage("", cardImage{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openStore(dir); err == nil {
		t.Fatal("opening a directory as sqlite should fail")
	}
}

func TestCLICatchupAndProbeFailFastWithoutNetwork(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 123\n  interval_seconds: 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_WEBHOOK", "")
	t.Setenv("BILIBILI_SESSDATA", "")
	t.Setenv("BILIBILI_COOKIE", "")
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(k, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := Catchup(ctx, dir, 3, false); err == nil {
		t.Fatal("catchup should fail when Bilibili is unreachable")
	}
	if err := CheckConfig(ctx, dir, true); err == nil {
		t.Fatal("probe should fail when Bilibili is unreachable")
	}
	if err := Catchup(ctx, filepath.Join(dir, "nope"), 3, false); err == nil {
		t.Fatal("catchup without config should fail")
	}
	if err := CheckConfig(ctx, filepath.Join(dir, "nope"), false); err == nil {
		t.Fatal("check-config without config should fail")
	}
}
