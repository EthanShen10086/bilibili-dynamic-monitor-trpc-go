package monitor

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGenWebTicketSignMatchesHMACSHA256(t *testing.T) {
	ts := "1735632000"
	got := genWebTicketSign(ts)
	mac := hmac.New(sha256.New, []byte("XgwSnGZ1p"))
	_, _ = mac.Write([]byte("ts" + ts))
	want := hex.EncodeToString(mac.Sum(nil))
	if got != want {
		t.Fatalf("genWebTicketSign(%s) = %s, want %s", ts, got, want)
	}
}

func TestIsFakeBuvid(t *testing.T) {
	if !isFakeBuvid("") {
		t.Fatal("empty should be fake")
	}
	if !isFakeBuvid("1766500000123456789infoc") {
		t.Fatal("unix nano infoc should be fake")
	}
	if isFakeBuvid("A1B2C3D4-E5F6-7890-ABCD-EF123456789012345infoc") {
		t.Fatal("real SPI buvid3 should not be fake")
	}
}

func TestBiliSessionBootstrapHeadersCookiesAndCooldown(t *testing.T) {
	var spiCalls, ticketCalls, navCalls, feedCalls atomic.Int32
	var mu sync.Mutex
	var lastFeedHeaders http.Header
	var bNuts []string
	var persistedB3, persistedB4 string
	var events []string

	now := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	var emptyMode atomic.Bool
	var hardRiskCode atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			spiCalls.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "b_nut", Value: "1735600000", Path: "/"})
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"REAL-UUID-B3-12345infoc","b_4":"REAL-B4-TOKEN"}}`))
		case "/bapis/bilibili.api.ticket.v1.Ticket/GenWebTicket":
			if r.Method != http.MethodPost {
				t.Errorf("GenWebTicket method = %s, want POST", r.Method)
			}
			ts := r.URL.Query().Get("context[ts]")
			if r.URL.Query().Get("hexsign") != genWebTicketSign(ts) {
				t.Errorf("invalid hexsign for ts=%s", ts)
			}
			if r.URL.Query().Get("csrf") != "user-jct-val" {
				t.Errorf("csrf = %q, want user-jct-val", r.URL.Query().Get("csrf"))
			}
			ticketCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"ticket":"test-ticket-val","ttl":259200,"nav":{"img":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/web-interface/nav":
			navCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/polymer/web-dynamic/v1/feed/space":
			feedCalls.Add(1)
			mu.Lock()
			lastFeedHeaders = r.Header.Clone()
			for _, part := range strings.Split(r.Header.Get("Cookie"), ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
				if ok && k == "b_nut" {
					bNuts = append(bNuts, v)
				}
			}
			mu.Unlock()
			if code := hardRiskCode.Load(); code != 0 {
				if code == http.StatusPreconditionFailed {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
				_, _ = w.Write([]byte(`{"code":-352,"message":"风控校验失败"}`))
				return
			}
			if emptyMode.Load() {
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[]}}`))
				return
			}
			_, _ = w.Write(sampleFeedJSON("9001", "Tester", "hello", getNow().Unix()))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := newBiliClient("1766500000123456789infoc", "user-sessdata-secret")
	client.UserCookie = "bili_jct=user-jct-val; DedeUserID=42; SESSDATA=old-sess"
	client.Now = getNow
	client.HTTP.Transport = &rewriteTransport{target: u, base: srv.Client().Transport}
	client.OnSessionPersist = func(b3, b4 string) {
		mu.Lock()
		persistedB3, persistedB4 = b3, b4
		mu.Unlock()
	}
	client.OnSessionEvent = func(event string, details map[string]any) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}

	// Poll 1: bootstraps SPI + GenWebTicket, upgrades fake buvid3
	posts, err := client.List(context.Background(), 322005137)
	if err != nil || len(posts) != 1 {
		t.Fatalf("poll 1 failed: posts=%d err=%v", len(posts), err)
	}
	if spiCalls.Load() != 1 || ticketCalls.Load() != 1 {
		t.Fatalf("expected 1 SPI & 1 ticket call, got spi=%d ticket=%d", spiCalls.Load(), ticketCalls.Load())
	}
	if persistedB3 != "REAL-UUID-B3-12345infoc" || persistedB4 != "REAL-B4-TOKEN" {
		t.Fatalf("unexpected persisted buvids: %q %q", persistedB3, persistedB4)
	}

	// Verify browser headers and merged cookies (user cookies preserved, SESSDATA not clobbered)
	mu.Lock()
	hdr := lastFeedHeaders
	mu.Unlock()
	if hdr.Get("Sec-Ch-Ua-Platform") != `"macOS"` || hdr.Get("Sec-Fetch-Site") != "same-site" || hdr.Get("Origin") != "https://space.bilibili.com" {
		t.Fatalf("missing expected Chrome-on-macOS headers: %v", hdr)
	}
	cookieStr := hdr.Get("Cookie")
	for _, want := range []string{"buvid3=REAL-UUID-B3-12345infoc", "buvid4=REAL-B4-TOKEN", "bili_ticket=test-ticket-val", "bili_jct=user-jct-val", "DedeUserID=42", "SESSDATA=user-sessdata-secret"} {
		if !strings.Contains(cookieStr, want) {
			t.Fatalf("Cookie header %q missing %q", cookieStr, want)
		}
	}

	// Poll 2 (1 min later): cached session, no extra SPI/ticket calls, b_nut stays stable!
	advance(time.Minute)
	if _, err := client.List(context.Background(), 322005137); err != nil {
		t.Fatalf("poll 2 failed: %v", err)
	}
	if spiCalls.Load() != 1 || ticketCalls.Load() != 1 {
		t.Fatalf("poll 2 should reuse cached session, got spi=%d ticket=%d", spiCalls.Load(), ticketCalls.Load())
	}
	if len(bNuts) != 2 || bNuts[0] != bNuts[1] {
		t.Fatalf("b_nut should remain stable across requests, got %v", bNuts)
	}

	// Poll 3 & 4: empty_feed must NEVER churn SPI/GenWebTicket/nav, even after 40 minutes
	emptyMode.Store(true)
	advance(10 * time.Minute)
	if _, err := client.List(context.Background(), 322005137); err == nil {
		t.Fatal("expected empty_feed error")
	}
	advance(35 * time.Minute)
	if _, err := client.List(context.Background(), 322005137); err == nil {
		t.Fatal("expected empty_feed error")
	}
	if spiCalls.Load() != 1 || ticketCalls.Load() != 1 || navCalls.Load() != 0 {
		t.Fatalf("empty_feed must not churn SPI/ticket/nav, got spi=%d ticket=%d nav=%d", spiCalls.Load(), ticketCalls.Load(), navCalls.Load())
	}
	emptyMode.Store(false)

	// Poll 5 (46 min after boot, >30m cooldown): hard risk 412 refreshes SPI/ticket once
	hardRiskCode.Store(http.StatusPreconditionFailed)
	advance(time.Minute)
	if _, err := client.List(context.Background(), 322005137); err == nil {
		t.Fatal("expected 412 error")
	}
	if spiCalls.Load() != 2 || ticketCalls.Load() != 2 {
		t.Fatalf("hard risk 412 past 30m cooldown should refresh SPI/ticket, got spi=%d ticket=%d", spiCalls.Load(), ticketCalls.Load())
	}

	// Poll 6 (10 min later, inside 30m cooldown): hard risk -352 must NOT re-call SPI/ticket, but WBI retries independently
	hardRiskCode.Store(-352)
	advance(10 * time.Minute)
	if _, err := client.List(context.Background(), 322005137); err == nil {
		t.Fatal("expected -352 error")
	}
	if spiCalls.Load() != 2 || ticketCalls.Load() != 2 {
		t.Fatalf("hard risk inside 30m cooldown must not re-call SPI/ticket, got spi=%d ticket=%d", spiCalls.Load(), ticketCalls.Load())
	}
	if navCalls.Load() == 0 {
		t.Fatal("expected -352 to refresh WBI key independently via nav")
	}
	if len(events) < 2 || events[0] != "session_bootstrapped" || events[1] != "session_refreshed" {
		t.Fatalf("unexpected session events: %v", events)
	}
}

func TestBiliSessionGracefulFallbackOnBootstrapFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi", "/bapis/bilibili.api.ticket.v1.Ticket/GenWebTicket":
			w.WriteHeader(http.StatusInternalServerError)
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/polymer/web-dynamic/v1/feed/space":
			_, _ = w.Write(sampleFeedJSON("9002", "Tester", "still works", time.Now().Unix()))
		}
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := newBiliClient("fallback-buvid", "")
	client.HTTP.Transport = &rewriteTransport{target: u, base: srv.Client().Transport}

	posts, err := client.List(context.Background(), 322005137)
	if err != nil || len(posts) != 1 {
		t.Fatalf("List should succeed even when SPI/GenWebTicket fail: posts=%d err=%v", len(posts), err)
	}
}

func TestRedactMasksBuvid4AndBiliTicket(t *testing.T) {
	in := "Cookie: buvid3=abc; buvid4=def-456; bili_ticket=secret-ticket-999; SESSDATA=xyz"
	out := RedactSecrets(in)
	for _, secret := range []string{"abc", "def-456", "secret-ticket-999", "xyz"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked in %q", secret, out)
		}
	}
}
