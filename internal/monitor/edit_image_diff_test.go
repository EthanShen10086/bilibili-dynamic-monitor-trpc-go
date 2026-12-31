package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 120, G: 180, B: 240, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestEditImageDiffAddedOnly(t *testing.T) {
	prev := post{ID: "100", Text: "同一段正文", Images: nil}
	curr := post{ID: "100", Text: "同一段正文", Images: []string{"https://i0.hdslb.com/a.jpg", "https://i0.hdslb.com/b.jpg"}}
	c := buildCard("呆咪", false, curr, prev)
	if !strings.Contains(c.Body, "（正文未改动，仅配图变更）") {
		t.Fatalf("expected unchanged text note in body, got: %s", c.Body)
	}
	if !strings.Contains(c.Body, "📷 配图变化：0 张 → 2 张（新增 2 张）") {
		t.Fatalf("unexpected summary in body: %s", c.Body)
	}
	if len(c.Images) != 0 {
		t.Fatalf("expected c.Images cleared when grouped, got %v", c.Images)
	}
	if len(c.ImageGroups) != 1 {
		t.Fatalf("expected 1 image group, got %d", len(c.ImageGroups))
	}
	if !strings.Contains(c.ImageGroups[0].Label, "➕ 新增配图（2 张）") || c.ImageGroups[0].Optional {
		t.Fatalf("unexpected added group: %+v", c.ImageGroups[0])
	}
	if !slices.Equal(c.ImageGroups[0].URLs, []string{"https://i0.hdslb.com/a.jpg", "https://i0.hdslb.com/b.jpg"}) {
		t.Fatalf("unexpected added URLs: %v", c.ImageGroups[0].URLs)
	}
}

func TestEditImageDiffRemovedOnly(t *testing.T) {
	prev := post{ID: "101", Text: "旧正文", Images: []string{"https://i0.hdslb.com/1.jpg", "https://i0.hdslb.com/2.jpg", "https://i0.hdslb.com/3.jpg"}}
	curr := post{ID: "101", Text: "新正文", Images: []string{"https://i0.hdslb.com/2.jpg"}}
	c := buildCard("呆咪", false, curr, prev)
	if strings.Contains(c.Body, "正文未改动") {
		t.Fatalf("should not say text unchanged when text changed: %s", c.Body)
	}
	if !strings.Contains(c.Body, "📷 配图变化：3 张 → 1 张（删除 2 张，保留 1 张未变）") {
		t.Fatalf("unexpected summary: %s", c.Body)
	}
	if len(c.Images) != 0 {
		t.Fatalf("expected unchanged image not duplicated in c.Images, got %v", c.Images)
	}
	if len(c.ImageGroups) != 1 {
		t.Fatalf("expected 1 image group (removed only), got %d", len(c.ImageGroups))
	}
	g := c.ImageGroups[0]
	if !strings.Contains(g.Label, "➖ 删除配图（2 张）") || !g.Optional {
		t.Fatalf("unexpected removed group: %+v", g)
	}
	if !slices.Equal(g.URLs, []string{"https://i0.hdslb.com/1.jpg", "https://i0.hdslb.com/3.jpg"}) {
		t.Fatalf("unexpected removed URLs: %v", g.URLs)
	}
}

func TestEditImageDiffReplaced(t *testing.T) {
	prev := post{ID: "102", Text: "正文", Images: []string{"https://i0.hdslb.com/keep.jpg", "https://i0.hdslb.com/old.jpg"}}
	curr := post{ID: "102", Text: "正文", Images: []string{"https://i0.hdslb.com/keep.jpg", "https://i0.hdslb.com/new.jpg"}}
	c := buildCard("呆咪", false, curr, prev)
	if !strings.Contains(c.Body, "📷 配图变化：2 张 → 2 张（替换 1 张，保留 1 张未变）") {
		t.Fatalf("unexpected summary: %s", c.Body)
	}
	if len(c.ImageGroups) != 2 {
		t.Fatalf("expected 2 image groups (added + removed), got %d", len(c.ImageGroups))
	}
	if !strings.Contains(c.ImageGroups[0].Label, "➕ 新增配图（1 张）") || !slices.Equal(c.ImageGroups[0].URLs, []string{"https://i0.hdslb.com/new.jpg"}) {
		t.Fatalf("unexpected added group: %+v", c.ImageGroups[0])
	}
	if !strings.Contains(c.ImageGroups[1].Label, "➖ 删除配图（1 张）") || !slices.Equal(c.ImageGroups[1].URLs, []string{"https://i0.hdslb.com/old.jpg"}) {
		t.Fatalf("unexpected removed group: %+v", c.ImageGroups[1])
	}
}

func TestEditImageDiffMixedAddAndRemove(t *testing.T) {
	prev := post{ID: "103", Text: "正文", Images: []string{"https://i0.hdslb.com/keep.jpg", "https://i0.hdslb.com/del.jpg"}}
	curr := post{ID: "103", Text: "正文", Images: []string{"https://i0.hdslb.com/keep.jpg", "https://i0.hdslb.com/add1.jpg", "https://i0.hdslb.com/add2.jpg"}}
	c := buildCard("呆咪", false, curr, prev)
	if !strings.Contains(c.Body, "📷 配图变化：2 张 → 3 张（新增 2 张，删除 1 张，保留 1 张未变）") {
		t.Fatalf("unexpected summary: %s", c.Body)
	}
	if len(c.ImageGroups) != 2 {
		t.Fatalf("expected 2 image groups, got %d", len(c.ImageGroups))
	}
	if !slices.Equal(c.ImageGroups[0].URLs, []string{"https://i0.hdslb.com/add1.jpg", "https://i0.hdslb.com/add2.jpg"}) {
		t.Fatalf("unexpected added URLs: %v", c.ImageGroups[0].URLs)
	}
	if !slices.Equal(c.ImageGroups[1].URLs, []string{"https://i0.hdslb.com/del.jpg"}) {
		t.Fatalf("unexpected removed URLs: %v", c.ImageGroups[1].URLs)
	}
}

func TestEditImageDiffReorderedOnly(t *testing.T) {
	prev := post{ID: "104", Text: "正文", Images: []string{"https://i0.hdslb.com/a.jpg", "https://i0.hdslb.com/b.jpg"}}
	curr := post{ID: "104", Text: "正文", Images: []string{"https://i0.hdslb.com/b.jpg", "https://i0.hdslb.com/a.jpg"}}
	c := buildCard("呆咪", false, curr, prev)
	if !strings.Contains(c.Body, "📷 配图变化：2 张 → 2 张（调整顺序）") {
		t.Fatalf("unexpected summary: %s", c.Body)
	}
	if len(c.ImageGroups) != 1 {
		t.Fatalf("expected 1 image group for reordered, got %d", len(c.ImageGroups))
	}
	if !strings.Contains(c.ImageGroups[0].Label, "🔀 **调整后配图顺序（2 张）**") {
		t.Fatalf("unexpected reorder label: %s", c.ImageGroups[0].Label)
	}
	if !slices.Equal(c.ImageGroups[0].URLs, []string{"https://i0.hdslb.com/b.jpg", "https://i0.hdslb.com/a.jpg"}) {
		t.Fatalf("unexpected reordered URLs: %v", c.ImageGroups[0].URLs)
	}
}

func TestEditImageDiffTextOnlyUnchangedImages(t *testing.T) {
	imgs := []string{"https://i0.hdslb.com/a.jpg", "https://i0.hdslb.com/b.jpg"}
	prev := post{ID: "105", Text: "旧正文", Images: imgs}
	curr := post{ID: "105", Text: "新正文", Images: imgs}
	c := buildCard("呆咪", false, curr, prev)
	if strings.Contains(c.Body, "配图变化") || strings.Contains(c.Body, "正文未改动") {
		t.Fatalf("unexpected image change banner on text-only edit: %s", c.Body)
	}
	if len(c.ImageGroups) != 0 {
		t.Fatalf("expected no ImageGroups on text-only edit, got %+v", c.ImageGroups)
	}
	if !slices.Equal(c.Images, imgs) {
		t.Fatalf("expected c.Images preserved on text-only edit, got %v", c.Images)
	}
}

func TestEditImageDiffPersistentSQLiteCacheSurvivesRestartAnd404(t *testing.T) {
	widePNG := makeTestPNG(t, 200, 100)
	tallPNG := makeTestPNG(t, 100, 200)
	var oldDeleted atomic.Bool
	var uploadSeq atomic.Int32
	var lastWebhook map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img/old.png":
			if oldDeleted.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(widePNG)
		case "/img/new.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tallPNG)
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "tok_test", "expire": 7200})
		case "/open-apis/im/v1/images":
			n := uploadSeq.Add(1)
			key := "img_key_old"
			if n > 1 {
				key = "img_key_new"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]string{"image_key": key}})
		case "/hook":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			lastWebhook = payload
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldURL := srv.URL + "/img/old.png"
	newURL := srv.URL + "/img/new.png"
	feishuImages.Delete(oldURL)
	feishuImages.Delete(newURL)
	defer feishuImages.Delete(oldURL)
	defer feishuImages.Delete(newURL)

	dbPath := filepath.Join(t.TempDir(), "state.db")
	st1, err := openStore(dbPath)
	if err != nil {
		t.Fatalf("openStore 1: %v", err)
	}
	sender1 := feishu{Webhook: srv.URL + "/hook", AppID: "cli_test", AppSecret: "sec", API: srv.URL, HTTP: srv.Client(), Cache: st1}
	freshPost := post{ID: "200", Text: "首发正文", Images: []string{oldURL}}
	if err := sender1.Send(context.Background(), buildCard("呆咪", true, freshPost, post{})); err != nil {
		t.Fatalf("send fresh: %v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("close st1: %v", err)
	}

	// Simulate process restart + origin URL 404 after deletion.
	feishuImages.Delete(oldURL)
	oldDeleted.Store(true)
	st2, err := openStore(dbPath)
	if err != nil {
		t.Fatalf("openStore 2: %v", err)
	}
	defer func() { _ = st2.Close() }()

	sender2 := feishu{Webhook: srv.URL + "/hook", AppID: "cli_test", AppSecret: "sec", API: srv.URL, HTTP: srv.Client(), Cache: st2}
	editedPost := post{ID: "200", Text: "首发正文", Images: []string{newURL}}
	if err := sender2.Send(context.Background(), buildCard("呆咪", false, editedPost, freshPost)); err != nil {
		t.Fatalf("send edit after restart+404: %v", err)
	}

	raw, _ := json.Marshal(lastWebhook)
	s := string(raw)
	if !strings.Contains(s, "➕ 新增配图（1 张）") || !strings.Contains(s, "img_key_new") {
		t.Fatalf("expected added group with img_key_new, got: %s", s)
	}
	if !strings.Contains(s, "➖ 删除配图（1 张）") || !strings.Contains(s, "img_key_old") {
		t.Fatalf("expected removed group with cached img_key_old despite 404, got: %s", s)
	}
	// Verify cached width/height (200x100 wide) produced scale_type=fit_horizontal for img_key_old.
	cardObj := lastWebhook["card"].(map[string]any)
	elements := cardObj["elements"].([]any)
	foundOldWide := false
	for _, el := range elements {
		m, ok := el.(map[string]any)
		if ok && m["tag"] == "img" && m["img_key"] == "img_key_old" && m["scale_type"] == "fit_horizontal" {
			foundOldWide = true
		}
	}
	if !foundOldWide {
		t.Fatalf("expected cached wide dimensions (200x100) to render img_key_old with scale_type=fit_horizontal, payload: %s", s)
	}
}

func TestEditImageDiffRemoved404WithoutCacheGracefulFallback(t *testing.T) {
	tallPNG := makeTestPNG(t, 100, 200)
	var lastWebhook map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img/gone.png":
			w.WriteHeader(http.StatusNotFound)
		case "/img/added.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tallPNG)
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "tok_test", "expire": 7200})
		case "/open-apis/im/v1/images":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]string{"image_key": "img_key_added"}})
		case "/hook":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			lastWebhook = payload
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	goneURL := srv.URL + "/img/gone.png"
	addedURL := srv.URL + "/img/added.png"
	feishuImages.Delete(goneURL)
	feishuImages.Delete(addedURL)
	defer feishuImages.Delete(goneURL)
	defer feishuImages.Delete(addedURL)

	prev := post{ID: "201", Text: "正文", Images: []string{goneURL}}
	curr := post{ID: "201", Text: "正文", Images: []string{addedURL}}
	sender := feishu{Webhook: srv.URL + "/hook", AppID: "cli_test", AppSecret: "sec", API: srv.URL, HTTP: srv.Client()}
	if err := sender.Send(context.Background(), buildCard("呆咪", false, curr, prev)); err != nil {
		t.Fatalf("expected graceful fallback when uncached removed image 404s, got err: %v", err)
	}

	raw, _ := json.Marshal(lastWebhook)
	s := string(raw)
	if !strings.Contains(s, "📷 配图变化：1 张 → 1 张（替换 1 张）") {
		t.Fatalf("expected exact summary line even when removed image 404s, got: %s", s)
	}
	if !strings.Contains(s, "➕ 新增配图（1 张）") || !strings.Contains(s, "img_key_added") {
		t.Fatalf("expected added group rendered, got: %s", s)
	}
	if strings.Contains(s, "➖ 删除配图") {
		t.Fatalf("expected broken removed group label omitted when 0 removed images resolved, got: %s", s)
	}
}
