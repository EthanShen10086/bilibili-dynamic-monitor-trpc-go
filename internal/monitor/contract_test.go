package monitor

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestContract_FeishuInteractiveCardSchema(t *testing.T) {
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		c    card
	}{
		{
			name: "fresh_opus",
			c: buildCard("呆咪", true, post{
				ID: "1001", Author: "史诗级韭菜", PubTS: now.Unix(), Text: "市场观察：保持耐心",
			}, post{}),
		},
		{
			name: "edit_diff",
			c: buildCard("呆咪", false, post{
				ID: "1002", Author: "史诗级韭菜", PubTS: now.Unix(), Text: "新版本内容",
			}, post{
				ID: "1002", Author: "史诗级韭菜", PubTS: now.Unix(), Text: "旧版本内容",
			}),
		},
		{
			name: "video_card",
			c: buildCard("呆咪", true, post{
				ID: "1003", Author: "史诗级韭菜", PubTS: now.Unix(), Text: "第1346日复盘",
				Video: true, Bvid: "BV1contract99", Duration: 605, Jump: "https://www.bilibili.com/video/BV1contract99",
			}, post{}),
		},
		{
			name: "pin_card",
			c: buildPinCard("呆咪", post{
				ID: "1004", Author: "史诗级韭菜", PubTS: now.Unix(), Text: "主动态内容",
				PinRPID: "888", PinUser: "史诗级韭菜", PinText: "置顶补充说明", PinLikes: 12, PinReplies: 3, PinAt: now.Unix(),
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := cardPayload(tc.c, nil)
			if payload["msg_type"] != "interactive" {
				t.Fatalf("msg_type = %v, want interactive", payload["msg_type"])
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatalf("marshal card payload: %v", err)
			}
			var decoded struct {
				MsgType string `json:"msg_type"`
				Card    struct {
					Header struct {
						Template string `json:"template"`
						Title    struct {
							Tag     string `json:"tag"`
							Content string `json:"content"`
						} `json:"title"`
					} `json:"header"`
					Elements []map[string]any `json:"elements"`
				} `json:"card"`
			}
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal card contract: %v", err)
			}
			if decoded.Card.Header.Title.Content == "" {
				t.Fatal("missing card header title")
			}
			if len(decoded.Card.Elements) == 0 {
				t.Fatal("card elements must not be empty")
			}
		})
	}
}

func TestContract_BilibiliSpaceFeedPayload(t *testing.T) {
	body := []byte(`{
	  "code": 0,
	  "data": {
	    "items": [
	      {
	        "id_str": "110001",
	        "type": "DYNAMIC_TYPE_WORD",
	        "basic": {"comment_type": 17, "comment_id_str": "110001"},
	        "modules": {
	          "module_author": {"name": "史诗级韭菜", "pub_ts": 1798800000, "pub_time": "1分钟前"},
	          "module_dynamic": {"desc": {"text": "合约测试正文"}}
	        }
	      },
	      {
	        "id_str": "110002",
	        "type": "DYNAMIC_TYPE_FORWARD",
	        "basic": {"comment_type": 17, "comment_id_str": "110002"},
	        "modules": {
	          "module_author": {"name": "史诗级韭菜", "pub_ts": 1798800060, "pub_time": "刚刚"},
	          "module_dynamic": {"desc": {"text": "转发点评"}}
	        },
	        "orig": {
	          "id_str": "990001",
	          "type": "DYNAMIC_TYPE_NONE",
	          "modules": {
	            "module_dynamic": {
	              "major": {"type": "MAJOR_TYPE_NONE", "none": {"tips": "源动态已被作者删除"}}
	            }
	          }
	        }
	      }
	    ]
	  }
	}`)

	posts, err := parseSpaceFeed(body)
	if err != nil {
		t.Fatalf("parseSpaceFeed failed: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("want 2 posts, got %d", len(posts))
	}
	if posts[0].ID != "110001" || !strings.Contains(posts[0].Text, "合约测试正文") {
		t.Fatalf("unexpected post[0]: %+v", posts[0])
	}
	if posts[1].ID != "110002" || posts[1].Kind != postKindForward {
		t.Fatalf("unexpected forward post[1]: %+v", posts[1])
	}
	if !strings.Contains(posts[1].Orig, "源动态已被作者删除") {
		t.Fatalf("expected deleted origin tip preserved in Orig, got %q", posts[1].Orig)
	}
}
