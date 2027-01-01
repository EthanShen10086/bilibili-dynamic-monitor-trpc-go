package monitor

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

var benchFeedJSON = []byte(`{
  "code": 0,
  "data": {
    "items": [
      {
        "id_str": "120001",
        "type": "DYNAMIC_TYPE_WORD",
        "basic": {"comment_type": 17, "comment_id_str": "120001"},
        "modules": {
          "module_author": {"name": "史诗级韭菜", "pub_ts": 1798800000, "pub_time": "1分钟前"},
          "module_dynamic": {"desc": {"text": "基准测试动态内容：保持长期视角，关注资产质量与安全边际。"}}
        }
      },
      {
        "id_str": "120002",
        "type": "DYNAMIC_TYPE_AV",
        "basic": {"comment_type": 1, "comment_id_str": "120002"},
        "modules": {
          "module_author": {"name": "史诗级韭菜", "pub_ts": 1798800060, "pub_time": "刚刚"},
          "module_dynamic": {
            "major": {
              "type": "MAJOR_TYPE_ARCHIVE",
              "archive": {"title": "第1346日复盘", "desc": "年度总结", "bvid": "BV1bench1234", "duration_text": "12:34", "jump_url": "//www.bilibili.com/video/BV1bench1234"}
            }
          }
        }
      }
    ]
  }
}`)

func BenchmarkDynamicParse(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		posts, err := parseSpaceFeed(benchFeedJSON)
		if err != nil || len(posts) != 2 {
			b.Fatalf("parse failed: len=%d err=%v", len(posts), err)
		}
	}
}

func BenchmarkCardRender(b *testing.B) {
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	p := post{
		ID: "120001", Author: "史诗级韭菜", PubTS: now.Unix(),
		Text: "基准测试动态内容：保持长期视角，关注资产质量与安全边际。",
	}
	b.ReportAllocs()
	for b.Loop() {
		c := buildCard("呆咪", true, p, post{})
		_ = cardPayload(c, nil)
	}
}

func BenchmarkOutboxEnqueueClaimAck(b *testing.B) {
	dir := b.TempDir()
	st, err := openStore(filepath.Join(dir, "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		p := post{ID: fmt.Sprintf("%d", 100000+i), Author: "呆咪", Text: "bench item", PubTS: now.Unix()}
		if err := st.EnqueueOutbox("new", p, post{}, now, 3); err != nil {
			b.Fatal(err)
		}
		ev, ok, err := st.ClaimNextOutbox(now)
		if err != nil || !ok {
			b.Fatalf("claim failed: ok=%v err=%v", ok, err)
		}
		if err := st.MarkOutboxDelivered(ev, fingerprint(p), "", now); err != nil {
			b.Fatal(err)
		}
	}
}
