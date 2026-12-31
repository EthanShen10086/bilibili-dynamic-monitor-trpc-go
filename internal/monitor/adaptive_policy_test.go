package monitor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdaptivePolicyStepsUpAndBackDown(t *testing.T) {
	p := newAdaptivePolicy(time.Minute, false)
	if got := p.Interval(); got != 60*time.Second {
		t.Fatalf("initial interval = %v, want 60s", got)
	}
	// First 4 empty_feed polls (<5 samples): no step yet
	for i := 0; i < 4; i++ {
		if _, changed := p.Record(true); changed {
			t.Fatalf("poll %d should not adjust before min samples", i+1)
		}
	}
	// 5th empty_feed -> 75s
	ch, changed := p.Record(true)
	if !changed || ch.FromSeconds != 60 || ch.ToSeconds != 75 || ch.Reason != "empty_feed_high" {
		t.Fatalf("5th empty_feed change = (%+v, %v), want 60->75 empty_feed_high", ch, changed)
	}
	// 6th -> 90s, 7th -> 110s, 8th stays capped at 110s
	if ch, changed = p.Record(true); !changed || ch.ToSeconds != 90 {
		t.Fatalf("6th empty_feed = (%+v, %v), want ->90", ch, changed)
	}
	if ch, changed = p.Record(true); !changed || ch.ToSeconds != 110 {
		t.Fatalf("7th empty_feed = (%+v, %v), want ->110", ch, changed)
	}
	if _, changed = p.Record(true); changed || p.Interval() != 110*time.Second {
		t.Fatalf("8th empty_feed should stay capped at 110s, got %v (changed=%v)", p.Interval(), changed)
	}
	// 9th empty_feed (<10 samples): advisory still false
	if p.Advisory() {
		t.Fatal("advisory should be false before 10 samples")
	}
	// 10th empty_feed: >=10 samples & >=50% empty_feed without cookie -> advisory=true
	p.Record(true)
	p.Record(true)
	if !p.Advisory() {
		t.Fatal("expected policy advisory=true after 10 anonymous empty_feed polls")
	}

	// Feed enough ok polls to push rolling window empty_feed ratio < 15% and step all the way back to 60s.
	for i := 0; i < 25; i++ {
		p.Record(false)
	}
	if got := p.Interval(); got != 60*time.Second {
		t.Fatalf("recovered interval = %v, want 60s", got)
	}
	if p.Advisory() {
		t.Fatal("advisory should clear after recovery")
	}
}

func TestAdaptivePolicyNoAdvisoryWithCookie(t *testing.T) {
	p := newAdaptivePolicy(time.Minute, true)
	for i := 0; i < 12; i++ {
		p.Record(true)
	}
	if p.Advisory() {
		t.Fatal("policy advisory must stay false when SESSDATA/Cookie is configured")
	}
	if got := p.Interval(); got != 110*time.Second {
		t.Fatalf("interval should still adapt up to 110s, got %v", got)
	}
}

func TestAdaptivePolicyEmitsEventAndMetrics(t *testing.T) {
	root := t.TempDir()
	rec := newRecordingMetrics()
	a := &app{
		Config: Config{
			Root:     root,
			Mid:      322005137,
			Interval: time.Minute,
		},
		Source: policyStubSource{listErr: &biliError{Code: -1, Kind: "empty_feed", Retry: true, Text: "动态列表是空的：B 站返回 code 0 且 items 为空"}},
		Now:    func() time.Time { return time.Unix(1_700_000_000, 0) },
	}
	a.setMetrics(rec)

	for i := 0; i < 10; i++ {
		_, _ = a.fetchList(context.Background())
	}
	if rec.lastAdaptiveInterval != 110*time.Second {
		t.Fatalf("adaptive interval metric = %v, want 110s", rec.lastAdaptiveInterval)
	}
	if !rec.policyAdvisory[policyAdvisoryNeedSessData] {
		t.Fatal("expected policy_advisory{reason=need_sessdata} = true")
	}

	b, err := os.ReadFile(filepath.Join(root, "var", "events.log"))
	if err != nil {
		t.Fatalf("read events.log: %v", err)
	}
	found := false
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.Contains(line, "policy_adjusted") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("parse event: %v", err)
		}
		details, _ := ev["details"].(map[string]any)
		if ev["event"] == "policy_adjusted" && details["reason"] == "empty_feed_high" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected policy_adjusted event in events.log, got:\n%s", string(b))
	}
}

func TestStatusHealthTransientEmptyFeedWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	base := Status{
		UpdatedAt:       now,
		LastPoll:        now,
		LastListOK:      now.Add(-2 * time.Minute),
		LastError:       "B 站接口错误 (-1): 动态列表是空的：B 站返回 code 0 且 items 为空",
		Interval:        60,
		WaitSeconds:     75,
		Running:         true,
		EmptyListStreak: 2,
		EmptyListSince:  now.Add(-2 * time.Minute),
	}
	// < 4m transient empty_feed -> HEALTHY
	if err := base.Health(now); err != nil {
		t.Fatalf("expected HEALTHY during <4m transient empty_feed, got: %v", err)
	}
	// 3m59s -> still HEALTHY
	almost := base
	almost.LastListOK = now.Add(-3*time.Minute - 59*time.Second)
	if err := almost.Health(now); err != nil {
		t.Fatalf("expected HEALTHY at 3m59s empty_feed, got: %v", err)
	}
	// >= 4m empty_feed -> UNHEALTHY
	stale := base
	stale.LastListOK = now.Add(-4 * time.Minute)
	if err := stale.Health(now); err == nil {
		t.Fatal("expected UNHEALTHY when empty_feed lasts >= 4m")
	}
	// Hard error (412 / -352 / Feishu) -> UNHEALTHY immediately even if <4m and EmptyListStreak > 0
	for _, hardErr := range []string{
		"B 站接口错误 (412): 请求被拦截",
		"B 站接口错误 (-352): 风控校验失败",
		"飞书 webhook 返回 500",
	} {
		hard := base
		hard.LastError = hardErr
		if err := hard.Health(now); err == nil {
			t.Fatalf("expected UNHEALTHY immediately on hard error %q", hardErr)
		}
	}
}

type policyStubSource struct {
	items   []post
	listErr error
}

func (s policyStubSource) List(context.Context, int64) ([]post, error) {
	return s.items, s.listErr
}

func (s policyStubSource) Detail(context.Context, string) (post, error) {
	return post{}, nil
}

func (s policyStubSource) Pin(context.Context, int, string) (pinInfo, bool, error) {
	return pinInfo{}, false, nil
}
