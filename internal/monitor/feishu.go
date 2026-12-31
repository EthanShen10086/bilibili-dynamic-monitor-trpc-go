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
	API       string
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
	if len(c.Images) > 0 && f.AppID != "" && f.AppSecret != "" && len(keys) == 0 {
		return fmt.Errorf("配图没有上传成功")
	}
	payload := cardPayload(c, keys)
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
	defer closeBody(resp.Body)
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

func cardPayload(c card, keys []string) map[string]any {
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
	elements = append(elements, imageElements(keys, c.CompactImages)...)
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
	return map[string]any{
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
}

// imageElements 生成卡片配图元素。
// 视频/直播封面（compact=false）逐张用 img + mode=fit_horizontal 铺满展示。
// 动态配图只有 1 张时仍用 img + scale_type=crop_center + size=large（160x160 居中方图缩略图）。
// 动态配图 2 张及以上时改用飞书卡片 JSON 1.0 多图混排 img_combination 相册网格：
//   - 2 张、4 张：bisect（等分双列，每行两个等大正方形，最多 6 张）
//   - 3 张、5~9 张：trisect（等分三列，每行三个等大正方形，最多 9 张）
//
// 超过某个模式上限的图片不会显示，所以上传上限 9 张以内一块就能放下；万一更多则按 9 张一块拆分。
func imageElements(keys []string, compact bool) []any {
	var out []any
	if !compact || len(keys) <= 1 {
		for _, key := range keys {
			img := map[string]any{
				"tag":     "img",
				"img_key": key,
				"alt":     map[string]string{"tag": "plain_text", "content": "配图"},
				"preview": true,
			}
			if compact {
				// 动态配图：使用飞书卡片 JSON 1.0 官方字段 scale_type + size（large = 160x160 居中方图裁剪），
				// 避免历史字段 mode=crop_center + compact_width=true 对竖屏长图不裁剪的问题；点击 preview 仍可看原图。
				img["scale_type"] = "crop_center"
				img["size"] = "large"
			} else {
				img["mode"] = "fit_horizontal"
			}
			out = append(out, img)
		}
		return out
	}
	for len(keys) > 0 {
		chunk := keys
		if len(chunk) > 9 {
			chunk = keys[:9]
		}
		keys = keys[len(chunk):]
		if len(chunk) == 1 {
			out = append(out, imageElements(chunk, true)...)
			continue
		}
		mode := "trisect"
		if len(chunk) == 2 || len(chunk) == 4 {
			mode = "bisect"
		}
		list := make([]any, 0, len(chunk))
		for _, key := range chunk {
			list = append(list, map[string]any{"img_key": key})
		}
		out = append(out, map[string]any{
			"tag":              "img_combination",
			"combination_mode": mode,
			"corner_radius":    "8px",
			"img_list":         list,
		})
	}
	return out
}

func (f feishu) imageKeys(ctx context.Context, urls []string) ([]string, error) {
	urls = uniqueImages(urls)
	if len(urls) == 0 {
		return nil, nil
	}
	if f.AppID == "" || f.AppSecret == "" {
		// 自定义机器人不能直接引用外链图。没有应用凭证时先发文字卡片，配图要等上传通路接通。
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
		if cached, ok := feishuImages.Load(raw); ok {
			key, typed := cached.(string)
			if !typed {
				return nil, fmt.Errorf("配图缓存损坏")
			}
			keys = append(keys, key)
			continue
		}
		key, err := f.uploadImage(ctx, token, raw)
		if err != nil {
			return nil, err
		}
		feishuImages.Store(raw, key)
		keys = append(keys, key)
	}
	if len(keys) != len(urls) {
		return nil, fmt.Errorf("配图没有全部上传")
	}
	return keys, nil
}

func (f feishu) tenantToken(ctx context.Context) (string, error) {
	feishuTokenMu.Lock()
	defer feishuTokenMu.Unlock()
	if feishuToken != "" && feishuTokenApp == f.AppID && time.Now().Before(feishuTokenUntil) {
		return feishuToken, nil
	}
	body, err := json.Marshal(map[string]string{"app_id": f.AppID, "app_secret": f.AppSecret})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.apiBase()+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("飞书应用凭证不可用")
	}
	defer closeBody(resp.Body)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("飞书应用凭证不可用")
	}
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
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/*;q=0.8")
	resp, err := f.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("配图下载失败")
	}
	defer closeBody(resp.Body)
	img, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20+1))
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || len(img) == 0 {
		return "", fmt.Errorf("配图下载失败")
	}
	if len(img) > 10<<20 {
		return "", fmt.Errorf("配图超过飞书 10MB 限制")
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("image", imageFilename(img, resp.Header.Get("Content-Type")))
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
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, f.apiBase()+"/open-apis/im/v1/images", &buf)
	if err != nil {
		return "", err
	}
	up.Header.Set("Authorization", "Bearer "+token)
	up.Header.Set("Content-Type", w.FormDataContentType())
	got, err := f.client().Do(up)
	if err != nil {
		return "", fmt.Errorf("配图上传失败")
	}
	defer closeBody(got.Body)
	raw, err := io.ReadAll(io.LimitReader(got.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("配图上传失败")
	}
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

func (f feishu) apiBase() string {
	if strings.TrimSpace(f.API) != "" {
		return strings.TrimRight(f.API, "/")
	}
	return "https://open.feishu.cn"
}

func imageFilename(img []byte, contentType string) string {
	switch {
	case len(img) >= 3 && img[0] == 0xff && img[1] == 0xd8 && img[2] == 0xff:
		return "cover.jpg"
	case len(img) >= 8 && string(img[:8]) == "\x89PNG\r\n\x1a\n":
		return "cover.png"
	case len(img) >= 6 && (string(img[:6]) == "GIF87a" || string(img[:6]) == "GIF89a"):
		return "cover.gif"
	case len(img) >= 12 && string(img[:4]) == "RIFF" && string(img[8:12]) == "WEBP":
		return "cover.webp"
	}
	switch {
	case strings.Contains(contentType, "png"):
		return "cover.png"
	case strings.Contains(contentType, "gif"):
		return "cover.gif"
	case strings.Contains(contentType, "webp"):
		return "cover.webp"
	default:
		return "cover.jpg"
	}
}

func (f feishu) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}
