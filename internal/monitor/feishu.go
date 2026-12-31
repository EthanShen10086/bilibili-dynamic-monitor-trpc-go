package monitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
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

type imageCache interface {
	GetImage(url string) (cardImage, bool)
	PutImage(url string, im cardImage) error
}

type feishu struct {
	Webhook   string
	Secret    string
	AppID     string
	AppSecret string
	API       string
	HTTP      *http.Client
	Cache     imageCache
	Metrics   Metrics
}

func (f feishu) observe(op string, start time.Time, err error) {
	if f.Metrics == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	f.Metrics.ObserveFeishu(op, outcome, time.Since(start))
}

func (f feishu) incCache(result string) {
	if f.Metrics != nil {
		f.Metrics.IncImageCache(result)
	}
}

func (f feishu) Send(ctx context.Context, c card) error {
	if f.Webhook == "" {
		return fmt.Errorf("还没有配置飞书 Webhook")
	}
	images, groups, err := f.resolveCardMedia(ctx, c)
	if err != nil {
		return err
	}
	payload := cardPayload(c, images, groups...)
	if f.Secret != "" {
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		payload["timestamp"] = stamp
		payload["sign"] = feishuSign(stamp, f.Secret)
	}
	return f.postWebhook(ctx, payload)
}

func (f feishu) hasUploadCreds() bool {
	return f.AppID != "" && f.AppSecret != ""
}

func (f feishu) resolveCardMedia(ctx context.Context, c card) ([]cardImage, []renderedImageGroup, error) {
	if len(c.ImageGroups) > 0 {
		var groups []renderedImageGroup
		for _, g := range c.ImageGroups {
			imgs, err := f.resolveImageGroup(ctx, g)
			if err != nil {
				return nil, nil, err
			}
			if len(imgs) > 0 {
				groups = append(groups, renderedImageGroup{Label: g.Label, Images: imgs})
			}
		}
		return nil, groups, nil
	}
	images, err := f.imageKeys(ctx, c.Images)
	if err != nil {
		return nil, nil, err
	}
	if len(c.Images) > 0 && f.hasUploadCreds() && len(images) == 0 {
		return nil, nil, fmt.Errorf("配图没有上传成功")
	}
	return images, nil, nil
}

func (f feishu) resolveImageGroup(ctx context.Context, g imageGroup) ([]cardImage, error) {
	if g.Optional {
		return f.imageKeysBestEffort(ctx, g.URLs), nil
	}
	imgs, err := f.imageKeys(ctx, g.URLs)
	if err != nil {
		return nil, err
	}
	if len(g.URLs) > 0 && f.hasUploadCreds() && len(imgs) == 0 {
		return nil, fmt.Errorf("配图没有上传成功")
	}
	return imgs, nil
}

func (f feishu) postWebhook(ctx context.Context, payload map[string]any) (retErr error) {
	start := time.Now()
	defer func() { f.observe("webhook", start, retErr) }()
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
	return parseFeishuResponse(resp.StatusCode, raw)
}

func parseFeishuResponse(statusCode int, raw []byte) error {
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("飞书 HTTP %d", statusCode)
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

func larkDiv(content string) map[string]any {
	return map[string]any{
		"tag":  "div",
		"text": map[string]string{"tag": "lark_md", "content": content},
	}
}

func cardActions(c card) []any {
	actions := c.Actions
	if len(actions) == 0 {
		button := c.Button
		if button == "" {
			button = "查看动态"
		}
		actions = []cardAction{{Label: button, URL: c.Link, Primary: c.Primary}}
	}
	out := make([]any, 0, len(actions))
	for _, act := range actions {
		kind := "default"
		if act.Primary {
			kind = "primary"
		}
		out = append(out, map[string]any{
			"tag":  "button",
			"type": kind,
			"text": map[string]string{"tag": "plain_text", "content": act.Label},
			"url":  act.URL,
		})
	}
	return out
}

func cardPayload(c card, images []cardImage, groups ...renderedImageGroup) map[string]any {
	var elements []any
	if strings.TrimSpace(c.Body) != "" {
		elements = append(elements, larkDiv(c.Body))
	}
	if len(groups) > 0 {
		for _, g := range groups {
			if len(g.Images) == 0 {
				continue
			}
			if strings.TrimSpace(g.Label) != "" {
				elements = append(elements, larkDiv(g.Label))
			}
			elements = append(elements, imageElements(g.Images, c.CompactImages)...)
		}
	} else {
		elements = append(elements, imageElements(images, c.CompactImages)...)
	}
	if strings.TrimSpace(c.Quote) != "" {
		elements = append(elements, map[string]any{"tag": "hr"}, larkDiv(c.Quote))
	}
	if strings.TrimSpace(c.Footer) != "" {
		elements = append(elements, larkDiv(c.Footer))
	}
	elements = append(elements,
		map[string]any{"tag": "hr"},
		map[string]any{"tag": "action", "actions": cardActions(c)},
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

// cardImage 是一张已上传到飞书的配图。Width/Height 为下载时读到的原始像素尺寸，
// 读不出尺寸时为 0，此时按竖图/方图处理（保持紧凑方图缩略）。
type cardImage struct {
	Key    string
	Width  int
	Height int
}

// wide 判断是否为横向宽图。宽图若按 1:1 居中裁剪，左右两侧的文字会被切掉。
func (im cardImage) wide() bool {
	return im.Width > 0 && im.Height > 0 && im.Width*100 > im.Height*105
}

func plainImages(keys []string) []cardImage {
	out := make([]cardImage, 0, len(keys))
	for _, key := range keys {
		out = append(out, cardImage{Key: key})
	}
	return out
}

func imageAlt() map[string]string {
	return map[string]string{"tag": "plain_text", "content": "配图"}
}

// compactImage 生成一张动态配图的 img 组件，点击均可预览原图（preview=true）。
//   - 竖图/方图/尺寸未知：scale_type=crop_center + size=large，160x160 居中方图缩略图。
//   - 横向宽图：scale_type=fit_horizontal，完整展示整张图、不裁剪左右边缘；
//     宽图本身高度小于宽度，展示高度天然紧凑。
func compactImage(im cardImage) map[string]any {
	img := map[string]any{
		"tag":           "img",
		"img_key":       im.Key,
		"alt":           imageAlt(),
		"preview":       true,
		"corner_radius": "8px",
	}
	if im.wide() {
		img["scale_type"] = "fit_horizontal"
		return img
	}
	img["scale_type"] = "crop_center"
	img["size"] = "large"
	return img
}

// albumColumns 是多图网格每行的列数，与旧机器人一致的三列网格。
const albumColumns = 3

// albumRow 生成一行三列分栏。不足三张时用空列补齐，保证 2 张图也只占 1/3 宽度，
// 不会像 img_combination bisect 那样被撑成半张卡片宽的大方块。
// flex_mode=none + width=weighted 让三列都按 1:1:1 等分；
// horizontal_spacing=default（8px）在相邻图片之间留出清晰间隔。
func albumRow(row []cardImage) map[string]any {
	cols := make([]any, 0, albumColumns)
	for _, im := range row {
		cols = append(cols, map[string]any{
			"tag":            "column",
			"width":          "weighted",
			"weight":         1,
			"vertical_align": "top",
			"elements":       []any{compactImage(im)},
		})
	}
	for len(cols) < albumColumns {
		cols = append(cols, map[string]any{
			"tag":            "column",
			"width":          "weighted",
			"weight":         1,
			"vertical_align": "top",
			"elements":       []any{},
		})
	}
	return map[string]any{
		"tag":                "column_set",
		"flex_mode":          "none",
		"horizontal_spacing": "default",
		"columns":            cols,
	}
}

// imageElements 生成卡片配图元素。
// 视频/直播封面（compact=false）逐张用 img + mode=fit_horizontal 铺满展示。
// 动态配图只有 1 张时单独展示：竖图为 160x160 居中方图，横图完整展示不裁剪。
// 动态配图 2 张及以上时按每行 3 列的 column_set 网格排列，每张都是独立 img 组件，
// 点击 preview 可查看原图；列间距 8px，末行不足 3 张用空列补齐。
func imageElements(images []cardImage, compact bool) []any {
	var out []any
	if !compact {
		for _, im := range images {
			out = append(out, map[string]any{
				"tag":     "img",
				"img_key": im.Key,
				"alt":     imageAlt(),
				"preview": true,
				"mode":    "fit_horizontal",
			})
		}
		return out
	}
	if len(images) == 1 {
		img := compactImage(images[0])
		if !images[0].wide() {
			// 单张方图缩略图保持原样，不加圆角。
			delete(img, "corner_radius")
		}
		return append(out, img)
	}
	for start := 0; start < len(images); start += albumColumns {
		end := start + albumColumns
		if end > len(images) {
			end = len(images)
		}
		out = append(out, albumRow(images[start:end]))
	}
	return out
}

func (f feishu) imageKeys(ctx context.Context, urls []string) ([]cardImage, error) {
	return f.resolveImages(ctx, urls, false)
}

func (f feishu) imageKeysBestEffort(ctx context.Context, urls []string) []cardImage {
	images, err := f.resolveImages(ctx, urls, true)
	if err != nil {
		return images
	}
	return images
}

func (f feishu) lookupCachedImage(raw string) (cardImage, bool, error) {
	if cached, ok := feishuImages.Load(raw); ok {
		im, typed := cached.(cardImage)
		if !typed {
			return cardImage{}, false, fmt.Errorf("配图缓存损坏")
		}
		f.incCache("mem_hit")
		return im, true, nil
	}
	if f.Cache != nil {
		if im, ok := f.Cache.GetImage(raw); ok {
			feishuImages.Store(raw, im)
			f.incCache("db_hit")
			return im, true, nil
		}
	}
	f.incCache("miss")
	return cardImage{}, false, nil
}

func (f feishu) resolveImages(ctx context.Context, urls []string, bestEffort bool) ([]cardImage, error) {
	urls = uniqueImages(urls)
	if len(urls) == 0 || !f.hasUploadCreds() {
		// 自定义机器人不能直接引用外链图。没有应用凭证时先发文字卡片，配图要等上传通路接通。
		return nil, nil
	}
	if len(urls) > 9 {
		urls = urls[:9]
	}
	var token string
	images := make([]cardImage, 0, len(urls))
	for _, raw := range urls {
		im, hit, err := f.lookupCachedImage(raw)
		if err != nil {
			if bestEffort {
				continue
			}
			return nil, err
		}
		if hit {
			images = append(images, im)
			continue
		}
		if token == "" {
			token, err = f.tenantToken(ctx)
			if err != nil {
				if bestEffort {
					return images, nil
				}
				return nil, err
			}
		}
		im, err = f.uploadImage(ctx, token, raw)
		if err != nil {
			if bestEffort {
				continue
			}
			return nil, err
		}
		feishuImages.Store(raw, im)
		if f.Cache != nil {
			logClose(f.Cache.PutImage(raw, im))
		}
		images = append(images, im)
	}
	if !bestEffort && len(images) != len(urls) {
		return nil, fmt.Errorf("配图没有全部上传")
	}
	return images, nil
}

func (f feishu) tenantToken(ctx context.Context) (token string, retErr error) {
	feishuTokenMu.Lock()
	defer feishuTokenMu.Unlock()
	if feishuToken != "" && feishuTokenApp == f.AppID && time.Now().Before(feishuTokenUntil) {
		return feishuToken, nil
	}
	start := time.Now()
	defer func() { f.observe("tenant_token", start, retErr) }()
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

func (f feishu) uploadImage(ctx context.Context, token, rawURL string) (cardImage, error) {
	img, contentType, err := f.downloadImage(ctx, rawURL)
	if err != nil {
		return cardImage{}, err
	}
	key, err := f.postImage(ctx, token, img, contentType)
	if err != nil {
		return cardImage{}, err
	}
	width, height := imageSize(img)
	return cardImage{Key: key, Width: width, Height: height}, nil
}

func (f feishu) downloadImage(ctx context.Context, rawURL string) (img []byte, contentType string, retErr error) {
	start := time.Now()
	defer func() { f.observe("image_download", start, retErr) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Referer", "https://www.bilibili.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/*;q=0.8")
	resp, err := f.client().Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("配图下载失败")
	}
	defer closeBody(resp.Body)
	img, err = io.ReadAll(io.LimitReader(resp.Body, 10<<20+1))
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || len(img) == 0 {
		return nil, "", fmt.Errorf("配图下载失败")
	}
	if len(img) > 10<<20 {
		return nil, "", fmt.Errorf("配图超过飞书 10MB 限制")
	}
	return img, resp.Header.Get("Content-Type"), nil
}

func (f feishu) postImage(ctx context.Context, token string, img []byte, contentType string) (key string, retErr error) {
	start := time.Now()
	defer func() { f.observe("image_upload", start, retErr) }()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("image", imageFilename(img, contentType))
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

// imageSize 读取图片像素尺寸，不产生额外网络请求（复用上传前已下载的字节）。
// 支持 JPEG/PNG/GIF（标准库）以及 WebP（自行解析文件头）。无法识别时返回 0, 0。
func imageSize(img []byte) (int, int) {
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(img)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		return cfg.Width, cfg.Height
	}
	return webpSize(img)
}

func webpSize(b []byte) (int, int) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0
	}
	le16 := func(p []byte) int { return int(p[0]) | int(p[1])<<8 }
	le24 := func(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 }
	switch string(b[12:16]) {
	case "VP8X":
		return le24(b[24:27]) + 1, le24(b[27:30]) + 1
	case "VP8L":
		if b[20] != 0x2f {
			return 0, 0
		}
		bits := uint32(b[21]) | uint32(b[22])<<8 | uint32(b[23])<<16 | uint32(b[24])<<24
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1
	case "VP8 ":
		if b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0
		}
		return le16(b[26:28]) & 0x3fff, le16(b[28:30]) & 0x3fff
	}
	return 0, 0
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
