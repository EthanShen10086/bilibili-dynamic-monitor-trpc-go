package monitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

func feishuSign(stamp, secret string) string {
	mac := hmac.New(sha256.New, []byte(stamp+"\n"+secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

type sender interface {
	Send(ctx context.Context, c card) error
}

type feishu struct {
	Webhook string
	Secret  string
	HTTP    *http.Client
}

func (f feishu) Send(ctx context.Context, c card) error {
	if f.Webhook == "" {
		return fmt.Errorf("还没有配置飞书 Webhook")
	}
	payload := map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"config": map[string]any{"wide_screen_mode": true},
			"header": map[string]any{
				"template": c.Template,
				"title":    map[string]string{"tag": "plain_text", "content": c.Title},
			},
			"elements": []any{
				map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": c.Body}},
				map[string]any{"tag": "hr"},
				map[string]any{"tag": "action", "actions": []any{
					map[string]any{
						"tag":  "button",
						"type": "default",
						"text": map[string]string{"tag": "plain_text", "content": "查看当前动态"},
						"url":  c.Link,
					},
				}},
			},
		},
	}
	if f.Secret != "" {
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		payload["timestamp"] = stamp
		payload["sign"] = feishuSign(stamp, f.Secret)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(body) > 28*1024 {
		return fmt.Errorf("飞书卡片超过长度限制")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.Webhook, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := f.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("飞书 HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code *int `json:"code"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Code == nil {
		return fmt.Errorf("飞书返回无法解析")
	}
	if *out.Code != 0 {
		return fmt.Errorf("飞书返回 %d", *out.Code)
	}
	return nil
}
