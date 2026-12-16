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
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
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
	Webhook   string
	Secret    string
	AppID     string
	AppSecret string
	HTTP      *http.Client
}

func (f feishu) Send(ctx context.Context, c card) error {
	if f.Webhook == "" {
		return fmt.Errorf("还没有配置飞书 Webhook")
	}
	keys, err := f.imageKeys(ctx, c.Images)
	if err != nil {
		return err
	}
	button := c.Button
	if button == "" {
		button = "查看动态"
	}
	kind := "default"
	if c.Primary {
		kind = "primary"
	}
	elements := []any{
		map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": c.Body}},
	}
	for _, key := range keys {
		elements = append(elements, map[string]any{
			"tag":     "img",
			"img_key": key,
			"alt":     map[string]string{"tag": "plain_text", "content": "配图"},
			"mode":    "fit_horizontal",
			"preview": true,
		})
	}
	if strings.TrimSpace(c.Footer) != "" {
		elements = append(elements, map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": c.Footer}})
	}
	elements = append(elements,
		map[string]any{"tag": "hr"},
		map[string]any{"tag": "action", "actions": []any{
			map[string]any{
				"tag":  "button",
				"type": kind,
				"text": map[string]string{"tag": "plain_text", "content": button},
				"url":  c.Link,
			},
		}},
	)
	payload := map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"config": map[string]any{"wide_screen_mode": true},
			"header": map[string]any{
				"template": c.Template,
				"title":    map[string]string{"tag": "plain_text", "content": c.Title},
			},
			"elements": elements,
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

var (
	feishuTokenMu    sync.Mutex
	feishuToken      string
	feishuTokenApp   string
	feishuTokenUntil time.Time
	feishuImages     sync.Map
)

func (f feishu) imageKeys(ctx context.Context, urls []string) ([]string, error) {
	if len(urls) == 0 || f.AppID == "" || f.AppSecret == "" {
		return nil, nil
	}
	if len(urls) > 9 {
		urls = urls[:9]
	}
	token, err := f.tenantToken(ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(urls))
	for _, raw := range urls {
		if raw == "" {
			continue
		}
		if cached, ok := feishuImages.Load(raw); ok {
			keys = append(keys, cached.(string))
			continue
		}
		key, err := f.uploadImage(ctx, token, raw)
		if err != nil {
			return nil, err
		}
		feishuImages.Store(raw, key)
		keys = append(keys, key)
	}
	return keys, nil
}

func (f feishu) tenantToken(ctx context.Context) (string, error) {
	feishuTokenMu.Lock()
	defer feishuTokenMu.Unlock()
	if feishuToken != "" && feishuTokenApp == f.AppID && time.Now().Before(feishuTokenUntil) {
		return feishuToken, nil
	}
	body, _ := json.Marshal(map[string]string{"app_id": f.AppID, "app_secret": f.AppSecret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("飞书应用凭证不可用")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Code   int    `json:"code"`
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Code != 0 || out.Token == "" {
		return "", fmt.Errorf("飞书应用凭证不可用")
	}
	feishuToken = out.Token
	feishuTokenApp = f.AppID
	wait := out.Expire - 120
	if wait < 60 {
		wait = 60
	}
	feishuTokenUntil = time.Now().Add(time.Duration(wait) * time.Second)
	return feishuToken, nil
}

func (f feishu) uploadImage(ctx context.Context, token, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Referer", "https://www.bilibili.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := f.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("配图下载失败")
	}
	defer resp.Body.Close()
	img, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || len(img) == 0 {
		return "", fmt.Errorf("配图下载失败")
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("image", "cover.jpg")
	if err != nil {
		return "", err
	}
	if _, err := part.Write(img); err != nil {
		return "", err
	}
	if err := w.WriteField("image_type", "message"); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://open.feishu.cn/open-apis/im/v1/images", &buf)
	if err != nil {
		return "", err
	}
	up.Header.Set("Authorization", "Bearer "+token)
	up.Header.Set("Content-Type", w.FormDataContentType())
	got, err := f.client().Do(up)
	if err != nil {
		return "", fmt.Errorf("配图上传失败")
	}
	defer got.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(got.Body, 1<<20))
	var out struct {
		Code int `json:"code"`
		Data struct {
			ImageKey string `json:"image_key"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Code != 0 || out.Data.ImageKey == "" {
		return "", fmt.Errorf("配图上传失败")
	}
	return out.Data.ImageKey, nil
}

func (f feishu) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}
