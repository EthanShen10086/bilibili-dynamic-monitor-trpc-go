package monitor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEdgeCases_BilibiliMalformedNullTruncatedJSON(t *testing.T) {
	badPayloads := [][]byte{
		nil,
		[]byte(""),
		[]byte("{truncated"),
		[]byte("null"),
		[]byte(`{"code":0,"data":null}`),
		[]byte(`{"code":0,"data":{"items":null}}`),
	}
	for i, raw := range badPayloads {
		posts, err := parseSpaceFeed(raw)
		if err == nil && len(posts) != 0 {
			t.Fatalf("case %d: expected empty or error for %q, got %d posts", i, string(raw), len(posts))
		}
	}
	for i, raw := range [][]byte{[]byte(""), []byte("{bad"), []byte("null")} {
		if _, err := parseDetail(raw); err == nil {
			t.Fatalf("detail case %d: expected error for %q", i, string(raw))
		}
	}
}

func TestEdgeCases_LongTextUnicodeAndMarkdownInjection(t *testing.T) {
	longText := strings.Repeat("通胀📈🚀\u200b**[inject](https://evil.example)**<at id=all></at>", 200) // > 10,000 chars
	p := post{
		ID:     "55501",
		Author: "史诗级韭菜",
		PubTS:  time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC).Unix(),
		Text:   longText,
		Ready:  true,
	}
	c := buildCard("呆咪", true, p, post{})
	payload := cardPayload(c, nil)
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal long unicode card failed: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("empty card payload")
	}
}

func TestEdgeCases_DuplicateDynamicIDsInFeed(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	dup := post{ID: "66601", Author: "呆咪", Summary: "dup item", Text: "dup item", PubTS: now.Unix(), Ready: true}
	send := &memSend{}
	a := &app{
		Config: Config{
			Root: dir, Mid: 123, DisplayName: "呆咪",
			Interval: time.Minute, DetailRefreshCount: 5, DetailRefreshEvery: time.Hour,
			Webhook: "https://example.invalid/hook",
		},
		Store:  st,
		Source: &memSource{items: []post{dup, dup, dup}},
		Send:   send,
		Now:    func() time.Time { return now },
	}
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("Poll with duplicate IDs failed: %v", err)
	}
	if len(send.cards) != 1 {
		t.Fatalf("expected exactly 1 card sent for duplicate feed items, got %d", len(send.cards))
	}
}

type slowPinSource struct {
	items []post
	delay time.Duration
}

func (s *slowPinSource) List(context.Context, int64) ([]post, error) { return s.items, nil }
func (s *slowPinSource) Detail(context.Context, string) (post, error) {
	return s.items[0], nil
}

func (s *slowPinSource) Pin(ctx context.Context, _ int, _ string) (pinInfo, bool, error) {
	select {
	case <-time.After(s.delay):
		return pinInfo{RPID: "p1", User: "u", Text: "late"}, true, nil
	case <-ctx.Done():
		return pinInfo{}, false, ctx.Err()
	}
}

func TestEdgeCases_PinnedCommentTimeoutDegradesNonBlocking(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	item := post{
		ID: "77701", Author: "呆咪", Summary: "important update", Text: "important update",
		PubTS: now.Unix(), CommentType: 17, CommentID: "77701", Ready: true,
	}
	send := &memSend{}
	a := &app{
		Config: Config{
			Root: dir, Mid: 123, DisplayName: "呆咪",
			Interval: time.Minute, DetailRefreshCount: 5, DetailRefreshEvery: time.Hour, PinCheckCount: 5,
			Webhook: "https://example.invalid/hook",
		},
		Store:      st,
		Source:     &slowPinSource{items: []post{item}, delay: 2 * time.Second},
		Send:       send,
		Now:        func() time.Time { return now },
		PinTimeout: 40 * time.Millisecond,
	}

	start := time.Now()
	if err := a.Poll(context.Background()); err != nil {
		t.Fatalf("Poll should degrade cleanly on pin timeout, got err: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("pin timeout did not bound Poll duration: took %s", elapsed)
	}
	if len(send.cards) != 1 {
		t.Fatalf("main dynamic must still be delivered on pin timeout, got %d cards", len(send.cards))
	}
}
