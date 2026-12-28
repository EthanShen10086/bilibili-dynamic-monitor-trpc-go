package monitor

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var mixinTab = [...]int{
	46, 47, 18, 2, 53, 8, 23, 32, 15, 50, 10, 31, 58, 3, 45, 35, 27, 43, 5, 49,
	33, 9, 42, 19, 29, 28, 14, 39, 12, 38, 41, 13, 37, 48, 7, 16, 24, 55, 40,
	61, 26, 17, 0, 1, 60, 51, 30, 4, 22, 25, 54, 21, 56, 59, 6, 63, 57, 62, 11,
	36, 20, 34, 44, 52,
}

func mixinKey(img, sub string) string {
	raw := img + sub
	var b strings.Builder
	for _, i := range mixinTab {
		if i >= 0 && i < len(raw) {
			b.WriteByte(raw[i])
		}
	}
	s := b.String()
	if len(s) > 32 {
		s = s[:32]
	}
	return s
}

func signQuery(params map[string]string, mixin string, now time.Time) string {
	params["wts"] = strconv.FormatInt(now.Unix(), 10)
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := strings.Map(func(r rune) rune {
			switch r {
			case '!', '\'', '(', ')', '*':
				return -1
			default:
				return r
			}
		}, params[k])
		parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
	}
	query := strings.Join(parts, "&")
	sum := md5.Sum([]byte(query + mixin))
	return query + "&w_rid=" + hex.EncodeToString(sum[:])
}

type source interface {
	List(ctx context.Context, mid int64) ([]post, error)
	Detail(ctx context.Context, id string) (post, error)
	Pin(ctx context.Context, commentType int, commentID string) (pinInfo, bool, error)
}

type pinInfo struct {
	RPID    string
	User    string
	Text    string
	Likes   int
	Replies int
	At      int64
}

type biliError struct {
	Code  int
	Text  string
	Retry bool
	Kind  string // "empty_feed", "rate_limit", or ""
}

func (e *biliError) Error() string {
	if e.Text != "" {
		return e.Text
	}
	return fmt.Sprintf("bilibili %d", e.Code)
}

type biliClient struct {
	HTTP     *http.Client
	Buvid    string
	Sessdata string
	Now      func() time.Time
	mu       sync.Mutex
	mixin    string
	expiry   time.Time
}

func newBiliClient(buvid, sessdata string) *biliClient {
	return &biliClient{
		HTTP:     &http.Client{Timeout: 15 * time.Second},
		Buvid:    buvid,
		Sessdata: strings.TrimSpace(sessdata),
		Now:      time.Now,
	}
}

func (c *biliClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *biliClient) signed(ctx context.Context, raw string, params map[string]string, referer string) ([]byte, error) {
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		mixin, err := c.wbi(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		query := signQuery(cloneParams(params), mixin, c.now())
		body, err := c.get(ctx, raw+"?"+query, referer)
		if err != nil {
			var be *biliError
			if errors.As(err, &be) && be.Code == -352 && attempt == 0 {
				last = err
				continue
			}
			return nil, err
		}
		return body, nil
	}
	return nil, last
}

func dmImgToken(raw string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))
	if len(encoded) >= 2 {
		return encoded[:len(encoded)-2]
	}
	return encoded
}

func cloneParams(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (c *biliClient) wbi(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.mixin != "" && c.now().Before(c.expiry) {
		return c.mixin, nil
	}
	body, err := c.do(ctx, "https://api.bilibili.com/x/web-interface/nav", "https://www.bilibili.com/", false)
	if err != nil {
		return "", err
	}
	var nav struct {
		Data struct {
			WBI struct {
				Img string `json:"img_url"`
				Sub string `json:"sub_url"`
			} `json:"wbi_img"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &nav) != nil || nav.Data.WBI.Img == "" || nav.Data.WBI.Sub == "" {
		return "", &biliError{Code: -1, Text: "拿不到 B 站签名参数", Retry: true}
	}
	c.mixin = mixinKey(urlKey(nav.Data.WBI.Img), urlKey(nav.Data.WBI.Sub))
	c.expiry = c.now().Add(30 * time.Minute)
	return c.mixin, nil
}

func urlKey(raw string) string {
	raw = strings.TrimRight(raw, "/")
	if i := strings.LastIndex(raw, "/"); i >= 0 {
		raw = raw[i+1:]
	}
	return strings.TrimSuffix(raw, ".png")
}

func (c *biliClient) get(ctx context.Context, raw, referer string) ([]byte, error) {
	return c.do(ctx, raw, referer, true)
}

func (c *biliClient) do(ctx context.Context, raw, referer string, checkCode bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Referer", referer)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	var cookies []string
	if c.Buvid != "" {
		cookies = append(cookies, "buvid3="+c.Buvid, "b_nut="+strconv.FormatInt(c.now().Unix(), 10))
	}
	if c.Sessdata != "" {
		cookies = append(cookies, "SESSDATA="+c.Sessdata)
	}
	if len(cookies) > 0 {
		req.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &biliError{Code: -1, Text: err.Error(), Retry: true}
	}
	defer closeBody(resp.Body)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, &biliError{Code: -1, Text: err.Error(), Retry: true}
	}
	if resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusTooManyRequests {
		return nil, &biliError{Code: -412, Text: "B 站暂时拒绝了请求", Retry: true, Kind: "rate_limit"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		kind := ""
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusPreconditionFailed {
			kind = "rate_limit"
		}
		return nil, &biliError{Code: resp.StatusCode, Text: fmt.Sprintf("B 站 HTTP %d", resp.StatusCode), Retry: resp.StatusCode >= 500, Kind: kind}
	}
	if !checkCode {
		return body, nil
	}
	var code struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &code) != nil {
		return nil, &biliError{Code: -1, Text: "B 站返回无法解析", Retry: true}
	}
	if code.Code != 0 {
		retry := code.Code == -412 || code.Code == -352 || code.Code == -509 || code.Code == -799
		kind := ""
		if code.Code == -412 || code.Code == -352 || code.Code == -509 || code.Code == -799 {
			kind = "rate_limit"
		}
		text := code.Message
		if text == "" {
			text = fmt.Sprintf("B 站返回 %d", code.Code)
		}
		return nil, &biliError{Code: code.Code, Text: text, Retry: retry, Kind: kind}
	}
	return body, nil
}

func (c *biliClient) List(ctx context.Context, mid int64) ([]post, error) {
	body, err := c.signed(ctx, "https://api.bilibili.com/x/polymer/web-dynamic/v1/feed/space", map[string]string{
		"host_mid":        strconv.FormatInt(mid, 10),
		"offset":          "",
		"timezone_offset": "-480",
		"platform":        "web",
		"web_location":    "333.1387",
		"features":        "itemOpusStyle,listOnlyfans,opusBigCover,onlyfansVote,forwardListHidden,decorationCard,commentsNewVersion,onlyfansAssetsV2,ugcDelete,onlyfansQaCard,avatarAutoTheme,sunflowerStyle,cardsEnhance,eva3CardOpus,eva3CardVideo,eva3CardComment,eva3CardUser",
		// 空间页会带上这些参数。缺少时接口常返回 code 0，但 items 是空的。
		// 参数齐全时仍可能偶发空列表，空响应不能当成没有新动态。
		"dm_img_list":            "[]",
		"dm_img_str":             dmImgToken("WebGL 1.0 (OpenGL ES 2.0 Chromium)"),
		"dm_cover_img_str":       dmImgToken("ANGLE (Apple, ANGLE Metal Renderer: Apple M4 Pro, Unspecified Version)Google Inc. (Apple)"),
		"dm_img_inter":           `{"ds":[],"wh":[5123,5241,81],"of":[92,184,92]}`,
		"x-bili-locale-json":     `{"c_locale":{"language":"zh","script":"Hans"},"always_translate":false}`,
		"x-bili-device-req-json": `{"platform":"web","device":"pc","spmid":"333.1387","mobi_app":"web_cn"}`,
	}, "https://space.bilibili.com/"+strconv.FormatInt(mid, 10)+"/dynamic")
	if err != nil {
		return nil, err
	}
	rawItems, err := spaceFeedItemCount(body)
	if err != nil {
		return nil, err
	}
	if rawItems == 0 {
		return nil, &biliError{Code: -1, Text: "动态列表是空的：B 站返回 code 0 且 items 为空", Retry: true, Kind: "empty_feed"}
	}
	posts, err := parseSpaceFeed(body)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		return nil, &biliError{Code: -1, Text: "动态列表是空的：接口有条目但没有解析出动态", Retry: true, Kind: "empty_feed"}
	}
	return posts, nil
}

func spaceFeedItemCount(body []byte) (int, error) {
	var out struct {
		Data struct {
			Items []json.RawMessage `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil {
		return 0, &biliError{Code: -1, Text: "动态列表无法解析", Retry: true}
	}
	return len(out.Data.Items), nil
}

type blockedInfo struct {
	BlockedType int    `json:"blocked_type"`
	Title       string `json:"title"`
	HintMessage string `json:"hint_message"`
	Button      struct {
		Text    string `json:"text"`
		JumpURL string `json:"jump_url"`
	} `json:"button"`
}

type feedMajor struct {
	Type string `json:"type"`
	Opus struct {
		Title   string `json:"title"`
		JumpURL string `json:"jump_url"`
		Summary struct {
			Text string `json:"text"`
		} `json:"summary"`
		Pics []picRef `json:"pics"`
	} `json:"opus"`
	Draw struct {
		Items []picRef `json:"items"`
	} `json:"draw"`
	Archive struct {
		Title        string       `json:"title"`
		Desc         string       `json:"desc"`
		Cover        string       `json:"cover"`
		Duration     flexDuration `json:"duration"`
		DurationText string       `json:"duration_text"`
		JumpURL      string       `json:"jump_url"`
		Bvid         string       `json:"bvid"`
		Badge        struct {
			Text string `json:"text"`
		} `json:"badge"`
	} `json:"archive"`
	Article struct {
		Title   string   `json:"title"`
		Desc    string   `json:"desc"`
		Covers  []string `json:"covers"`
		JumpURL string   `json:"jump_url"`
	} `json:"article"`
	Blocked *blockedInfo `json:"blocked"`
	Live    *struct {
		Title     string `json:"title"`
		Cover     string `json:"cover"`
		JumpURL   string `json:"jump_url"`
		DescFirst string `json:"desc_first"`
	} `json:"live"`
	LiveRcmd *struct {
		Content string `json:"content"`
	} `json:"live_rcmd"`
}

type feedOrigItem struct {
	ID    string `json:"id_str"`
	Type  string `json:"type"`
	Basic struct {
		IsOnlyFans bool `json:"is_only_fans"`
	} `json:"basic"`
	Modules struct {
		Author struct {
			Name      string `json:"name"`
			IconBadge *struct {
				Text string `json:"text"`
			} `json:"icon_badge"`
		} `json:"module_author"`
		Dynamic struct {
			Desc struct {
				Text string `json:"text"`
			} `json:"desc"`
			Major      feedMajor      `json:"major"`
			Additional *rawAdditional `json:"additional"`
		} `json:"module_dynamic"`
	} `json:"modules"`
}

func isChargingSignal(isOnlyFans bool, iconBadge, majorType, archiveBadge string, blocked *blockedInfo) bool {
	if isOnlyFans {
		return true
	}
	if strings.Contains(iconBadge, "充电") || strings.Contains(archiveBadge, "充电") {
		return true
	}
	if majorType == "MAJOR_TYPE_BLOCKED" {
		return true
	}
	if blocked != nil {
		combined := blocked.Title + " " + blocked.HintMessage + " " + blocked.Button.Text + " " + blocked.Button.JumpURL
		lower := strings.ToLower(combined)
		if blocked.BlockedType > 0 || strings.Contains(combined, "充电") || strings.Contains(combined, "铁粉") || strings.Contains(lower, "upower") || strings.Contains(lower, "onlyfans") {
			return true
		}
	}
	return false
}

func blockedHint(b *blockedInfo) string {
	if b == nil {
		return ""
	}
	title := strings.TrimSpace(b.Title)
	hint := strings.TrimSpace(b.HintMessage)
	if title != "" && hint != "" {
		if strings.Contains(hint, title) {
			return hint
		}
		return title + "\n" + hint
	}
	if hint != "" {
		return hint
	}
	return title
}

func parseLiveRcmd(content string) (title, cover, jump string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", "", ""
	}
	var payload struct {
		LivePlayInfo struct {
			Title string `json:"title"`
			Cover string `json:"cover"`
			Link  string `json:"link"`
		} `json:"live_play_info"`
	}
	if json.Unmarshal([]byte(content), &payload) != nil {
		return "", "", ""
	}
	return strings.TrimSpace(payload.LivePlayInfo.Title), strings.TrimSpace(payload.LivePlayInfo.Cover), strings.TrimSpace(payload.LivePlayInfo.Link)
}

func formatForwardOrig(orig *feedOrigItem) (quote string, images []string) {
	if orig == nil {
		return "", nil
	}
	major := orig.Modules.Dynamic.Major
	author := strings.TrimSpace(orig.Modules.Author.Name)
	title := strings.TrimSpace(major.Opus.Title)
	if title == "" {
		title = strings.TrimSpace(major.Archive.Title)
	}
	if title == "" {
		title = strings.TrimSpace(major.Article.Title)
	}
	body := strings.TrimSpace(major.Opus.Summary.Text)
	if body == "" {
		body = strings.TrimSpace(orig.Modules.Dynamic.Desc.Text)
	}
	if body == "" {
		body = strings.TrimSpace(major.Archive.Desc)
		if body == "-" {
			body = ""
		}
	}
	if body == "" {
		body = strings.TrimSpace(major.Article.Desc)
	}
	iconBadge := ""
	if orig.Modules.Author.IconBadge != nil {
		iconBadge = orig.Modules.Author.IconBadge.Text
	}
	origCharging := isChargingSignal(orig.Basic.IsOnlyFans, iconBadge, major.Type, major.Archive.Badge.Text, major.Blocked)
	text := title
	if body != "" && body != title {
		if text == "" {
			text = body
		} else {
			text = title + "\n" + body
		}
	}
	if origCharging {
		if text != "" {
			text = "【充电专属】" + text
		} else if hint := formatChargingHint(blockedHint(major.Blocked)); hint != "" {
			text = "【充电专属】" + hint
		} else {
			text = "【充电专属】"
		}
	}
	for _, pic := range major.Opus.Pics {
		images = appendImage(images, pic.URL, pic.Src)
	}
	for _, pic := range major.Draw.Items {
		images = appendImage(images, pic.Src, pic.URL)
	}
	for _, cover := range major.Article.Covers {
		images = appendImage(images, cover)
	}
	if len(images) == 0 && major.Archive.Cover != "" {
		images = appendImage(images, major.Archive.Cover)
	}
	if author == "" && text == "" {
		return "", images
	}
	if author != "" && text != "" {
		return "转发自 @" + author + "：" + text, images
	}
	if author != "" {
		return "转发自 @" + author, images
	}
	return text, images
}

func parseSpaceFeed(body []byte) ([]post, error) {
	var out struct {
		Data struct {
			Items []struct {
				ID    string `json:"id_str"`
				Type  string `json:"type"`
				Basic struct {
					CommentType int    `json:"comment_type"`
					CommentID   string `json:"comment_id_str"`
					IsOnlyFans  bool   `json:"is_only_fans"`
					JumpURL     string `json:"jump_url"`
				} `json:"basic"`
				Modules struct {
					Tag struct {
						Text string `json:"text"`
					} `json:"module_tag"`
					Author struct {
						Name      string    `json:"name"`
						PubTime   string    `json:"pub_time"`
						PubTS     flexInt64 `json:"pub_ts"`
						IconBadge *struct {
							Text string `json:"text"`
						} `json:"icon_badge"`
					} `json:"module_author"`
					Dynamic struct {
						Desc struct {
							Text string `json:"text"`
						} `json:"desc"`
						Major      feedMajor      `json:"major"`
						Additional *rawAdditional `json:"additional"`
					} `json:"module_dynamic"`
				} `json:"modules"`
				Orig *feedOrigItem `json:"orig"`
			} `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil, &biliError{Code: -1, Text: "动态列表无法解析", Retry: true}
	}
	posts := make([]post, 0, len(out.Data.Items))
	for _, item := range out.Data.Items {
		if item.ID == "" {
			continue
		}
		major := item.Modules.Dynamic.Major
		opus := major.Opus
		archive := major.Archive
		article := major.Article
		iconBadge := ""
		if item.Modules.Author.IconBadge != nil {
			iconBadge = item.Modules.Author.IconBadge.Text
		}
		charging := isChargingSignal(item.Basic.IsOnlyFans, iconBadge, major.Type, archive.Badge.Text, major.Blocked)
		chargingHint := blockedHint(major.Blocked)

		video := item.Type == "DYNAMIC_TYPE_AV" || major.Type == "MAJOR_TYPE_ARCHIVE"
		live := !video && (item.Type == "DYNAMIC_TYPE_LIVE_RCMD" || item.Type == "DYNAMIC_TYPE_LIVE" || major.Type == "MAJOR_TYPE_LIVE_RCMD" || major.Type == "MAJOR_TYPE_LIVE")
		kind := ""
		switch {
		case live:
			kind = postKindLive
		case item.Type == "DYNAMIC_TYPE_FORWARD":
			kind = postKindForward
		case !video && (item.Type == "DYNAMIC_TYPE_ARTICLE" || major.Type == "MAJOR_TYPE_ARTICLE"):
			kind = postKindArticle
		}

		title := strings.TrimSpace(opus.Title)
		jump := opus.JumpURL
		if title == "" {
			title = strings.TrimSpace(archive.Title)
			jump = archive.JumpURL
		}
		if title == "" {
			title = strings.TrimSpace(article.Title)
			if jump == "" {
				jump = article.JumpURL
			}
		}
		body := strings.TrimSpace(opus.Summary.Text)
		if body == "" {
			body = strings.TrimSpace(item.Modules.Dynamic.Desc.Text)
		}
		if body == "" {
			body = strings.TrimSpace(archive.Desc)
			if body == "-" {
				body = ""
			}
		}
		if body == "" {
			body = strings.TrimSpace(article.Desc)
		}
		var images []string
		for _, pic := range opus.Pics {
			images = appendImage(images, pic.URL, pic.Src)
		}
		for _, pic := range major.Draw.Items {
			images = appendImage(images, pic.Src, pic.URL)
		}
		for _, cover := range article.Covers {
			images = appendImage(images, cover)
		}
		if live {
			var liveCover, liveJump string
			if major.LiveRcmd != nil {
				lt, lc, lj := parseLiveRcmd(major.LiveRcmd.Content)
				if title == "" {
					title = lt
				}
				liveCover, liveJump = lc, lj
			}
			if major.Live != nil {
				if title == "" {
					title = strings.TrimSpace(major.Live.Title)
				}
				if body == "" {
					body = strings.TrimSpace(major.Live.DescFirst)
				}
				if liveCover == "" {
					liveCover = strings.TrimSpace(major.Live.Cover)
				}
				if liveJump == "" {
					liveJump = strings.TrimSpace(major.Live.JumpURL)
				}
			}
			if liveCover != "" {
				if cover := normalizeImageURL(liveCover); cover != "" {
					images = []string{cover}
				}
			}
			if liveJump != "" {
				jump = liveJump
			}
		}
		bodyText := title
		if body != "" && body != title {
			if bodyText == "" {
				bodyText = body
			} else {
				bodyText = title + "\n\n" + body
			}
		}
		if bodyText == "" {
			bodyText = body
		}
		if kind == postKindForward && item.Orig != nil {
			quote, origImages := formatForwardOrig(item.Orig)
			if quote != "" {
				if bodyText == "" || bodyText == "转发动态" {
					bodyText = quote
				} else {
					bodyText = bodyText + "\n\n" + quote
				}
			}
			if len(images) == 0 {
				images = origImages
			}
		}
		summary := bodyText
		if i := strings.IndexByte(summary, '\n'); i >= 0 {
			summary = strings.TrimSpace(summary[:i])
		}
		bvid := strings.TrimSpace(archive.Bvid)
		if video {
			if archive.JumpURL != "" {
				jump = archive.JumpURL
			} else if bvid != "" {
				jump = "https://www.bilibili.com/video/" + bvid
			}
		} else if jump == "" && bvid != "" {
			jump = "https://www.bilibili.com/video/" + bvid
		}
		if jump == "" {
			jump = strings.TrimSpace(item.Basic.JumpURL)
		}
		if bvid == "" {
			bvid = bvidFromLink(jump)
		}
		if video {
			if cover := normalizeImageURL(archive.Cover); cover != "" {
				images = []string{cover}
			}
		}
		ready := (video || kind == postKindLive || kind == postKindForward) && bodyText != ""
		additional := encodeAdditional(summarizeAdditional(item.Modules.Dynamic.Additional))
		if additional == "" && kind == postKindForward && item.Orig != nil {
			// 转发动态的附加卡片挂在原动态上。
			additional = encodeAdditional(summarizeAdditional(item.Orig.Modules.Dynamic.Additional))
		}
		posts = append(posts, post{
			ID:           item.ID,
			Author:       item.Modules.Author.Name,
			PubTS:        int64(item.Modules.Author.PubTS),
			PubLabel:     item.Modules.Author.PubTime,
			Summary:      summary,
			Text:         bodyText,
			Images:       images,
			Video:        video,
			Charging:     charging,
			ChargingHint: chargingHint,
			Kind:         kind,
			Additional:   additional,
			Bvid:         bvid,
			Duration:     archiveSeconds(archive.Duration, archive.DurationText),
			DurationText: strings.TrimSpace(archive.DurationText),
			Pinned:       item.Modules.Tag.Text == "置顶",
			Jump:         jump,
			CommentType:  item.Basic.CommentType,
			CommentID:    item.Basic.CommentID,
			Ready:        ready,
		})
	}
	return posts, nil
}

func (c *biliClient) Detail(ctx context.Context, id string) (post, error) {
	body, err := c.signed(ctx, "https://api.bilibili.com/x/polymer/web-dynamic/v1/opus/detail", map[string]string{
		"id": id,
	}, "https://www.bilibili.com/opus/"+id)
	if err != nil {
		return post{}, err
	}
	return parseDetail(body)
}

func (c *biliClient) Pin(ctx context.Context, commentType int, commentID string) (pinInfo, bool, error) {
	if commentType == 0 || commentID == "" {
		return pinInfo{}, false, nil
	}
	body, err := c.get(ctx, fmt.Sprintf("https://api.bilibili.com/x/v2/reply/main?type=%d&oid=%s&mode=3&ps=1", commentType, url.QueryEscape(commentID)), "https://www.bilibili.com/")
	if err != nil {
		return pinInfo{}, false, err
	}
	var out struct {
		Data struct {
			Top struct {
				Upper *struct {
					RPID   string    `json:"rpid_str"`
					Like   int       `json:"like"`
					RCount int       `json:"rcount"`
					CTime  flexInt64 `json:"ctime"`
					Member struct {
						Name string `json:"uname"`
					} `json:"member"`
					Content struct {
						Message string `json:"message"`
					} `json:"content"`
				} `json:"upper"`
			} `json:"top"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil {
		return pinInfo{}, false, &biliError{Code: -1, Text: "评论区无法解析", Retry: true}
	}
	upper := out.Data.Top.Upper
	if upper == nil || strings.TrimSpace(upper.Content.Message) == "" || upper.RPID == "" {
		return pinInfo{}, false, nil
	}
	return pinInfo{
		RPID:    upper.RPID,
		User:    upper.Member.Name,
		Text:    strings.TrimSpace(upper.Content.Message),
		Likes:   upper.Like,
		Replies: upper.RCount,
		At:      int64(upper.CTime),
	}, true, nil
}

type picRef struct {
	URL    string `json:"url"`
	Src    string `json:"src"`
	ImgSrc string `json:"img_src"`
}

func archiveSeconds(duration flexDuration, text string) int {
	if duration > 0 {
		return int(duration)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	var parsed flexDuration
	if err := parsed.UnmarshalJSON([]byte(`"` + text + `"`)); err != nil {
		return 0
	}
	return int(parsed)
}

type flexDuration int

func (d *flexDuration) UnmarshalJSON(b []byte) error {
	b = bytesTrim(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
		if strings.Contains(s, ":") {
			parts := strings.Split(s, ":")
			total := 0
			for _, part := range parts {
				n, err := strconv.Atoi(part)
				if err != nil {
					return err
				}
				total = total*60 + n
			}
			*d = flexDuration(total)
			return nil
		}
		n, err := strconv.Atoi(s)
		*d = flexDuration(n)
		return err
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*d = flexDuration(n)
	return nil
}

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	b = bytesTrim(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s == "" {
			return nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		*f = flexInt64(n)
		return err
	}
	var n int64
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexInt64(n)
	return nil
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func parseDetail(body []byte) (post, error) {
	var out struct {
		Data struct {
			Item struct {
				ID    string `json:"id_str"`
				Basic struct {
					CommentType int    `json:"comment_type"`
					CommentID   string `json:"comment_id_str"`
					JumpURL     string `json:"jump_url"`
					IsOnlyFans  bool   `json:"is_only_fans"`
				} `json:"basic"`
				Modules []detailModule `json:"modules"`
			} `json:"item"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil || out.Data.Item.ID == "" {
		return post{}, &biliError{Code: -1, Text: "动态详情无法解析", Retry: true}
	}
	p := post{
		ID:          out.Data.Item.ID,
		CommentType: out.Data.Item.Basic.CommentType,
		CommentID:   out.Data.Item.Basic.CommentID,
		Jump:        out.Data.Item.Basic.JumpURL,
		Charging:    out.Data.Item.Basic.IsOnlyFans,
	}
	var text strings.Builder
	var title string
	for _, module := range out.Data.Item.Modules {
		if module.Title != nil && strings.TrimSpace(module.Title.Text) != "" {
			title = strings.TrimSpace(module.Title.Text)
		}
		if module.Author != nil {
			p.Author = module.Author.Name
			p.PubLabel = module.Author.PubTime
			p.PubTS = int64(module.Author.PubTS)
			if p.Jump == "" {
				p.Jump = module.Author.JumpURL
			}
			if module.Author.IconBadge != nil && strings.Contains(module.Author.IconBadge.Text, "充电") {
				p.Charging = true
			}
		}
		if p.Additional == "" && module.Additional != nil {
			p.Additional = encodeAdditional(summarizeAdditional(module.Additional))
		}
		if module.Blocked != nil {
			if isChargingSignal(p.Charging, "", "", "", module.Blocked) {
				p.Charging = true
			}
			if hint := blockedHint(module.Blocked); hint != "" {
				p.ChargingHint = hint
			}
		}
		if module.Top != nil {
			for _, pic := range module.Top.Display.Album.Pics {
				p.Images = appendImage(p.Images, pic.URL, pic.Src)
			}
		}
		if module.Content == nil {
			continue
		}
		for _, para := range module.Content.Paragraphs {
			if p.Additional == "" {
				p.Additional = encodeAdditional(summarizeLinkCard(para.LinkCard))
			}
			p.Images = appendParagraphImages(p.Images, para.Pic, para.Pics)
			writeParagraphText(&text, para)
		}
	}
	p.Images = uniqueImages(p.Images)
	p.Text = strings.TrimSpace(text.String())
	if title != "" && !strings.HasPrefix(p.Text, title) {
		if p.Text == "" {
			p.Text = title
		} else {
			p.Text = title + "\n\n" + p.Text
		}
	}
	if p.Text == "" && len(p.Images) == 0 && !p.Charging {
		return post{}, fmt.Errorf("动态 %s 没有正文", p.ID)
	}
	if p.Text == "" && len(p.Images) > 0 {
		p.Text = "（配图动态）"
	}
	p.Summary = p.Text
	if i := strings.IndexByte(p.Summary, '\n'); i >= 0 {
		p.Summary = strings.TrimSpace(p.Summary[:i])
	}
	if p.Summary == "" && p.Charging {
		p.Summary = "【充电专属】"
	}
	return p, nil
}

type detailModule struct {
	Top *struct {
		Display struct {
			Album struct {
				Pics []picRef `json:"pics"`
			} `json:"album"`
		} `json:"display"`
	} `json:"module_top"`
	Title *struct {
		Text string `json:"text"`
	} `json:"module_title"`
	Author *struct {
		Name      string    `json:"name"`
		PubTime   string    `json:"pub_time"`
		PubTS     flexInt64 `json:"pub_ts"`
		JumpURL   string    `json:"jump_url"`
		IconBadge *struct {
			Text string `json:"text"`
		} `json:"icon_badge"`
	} `json:"module_author"`
	Blocked    *blockedInfo   `json:"module_blocked"`
	Additional *rawAdditional `json:"module_additional"`
	Content    *struct {
		Paragraphs []detailParagraph `json:"paragraphs"`
	} `json:"module_content"`
}

type detailParagraph struct {
	Text *struct {
		Nodes []detailNode `json:"nodes"`
	} `json:"text"`
	Pic  json.RawMessage `json:"pic"`
	Pics json.RawMessage `json:"pics"`
	List *struct {
		Items []struct {
			Nodes []detailNode `json:"nodes"`
		} `json:"items"`
	} `json:"list"`
	LinkCard *detailLinkCard `json:"link_card"`
}

type detailNode struct {
	Word *struct {
		Words string `json:"words"`
	} `json:"word"`
	Rich *struct {
		Text     string `json:"text"`
		OrigText string `json:"orig_text"`
	} `json:"rich"`
}

func writeParagraphText(text *strings.Builder, para detailParagraph) {
	wrote := false
	if para.Text != nil {
		for _, node := range para.Text.Nodes {
			if s := nodeText(node); s != "" {
				text.WriteString(s)
				wrote = true
			}
		}
	}
	if para.List != nil {
		for _, item := range para.List.Items {
			if wrote {
				text.WriteByte('\n')
			}
			for _, node := range item.Nodes {
				text.WriteString(nodeText(node))
			}
			wrote = true
		}
	}
	if wrote {
		text.WriteByte('\n')
	}
}

func nodeText(node detailNode) string {
	if node.Word != nil && node.Word.Words != "" {
		return node.Word.Words
	}
	if node.Rich != nil {
		if node.Rich.OrigText != "" {
			return node.Rich.OrigText
		}
		return node.Rich.Text
	}
	return ""
}

func appendParagraphImages(images []string, raws ...json.RawMessage) []string {
	for _, raw := range raws {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var block struct {
			Pics []picRef `json:"pics"`
			URL  string   `json:"url"`
			Src  string   `json:"src"`
		}
		if json.Unmarshal(raw, &block) == nil {
			images = appendImage(images, block.URL, block.Src)
			for _, pic := range block.Pics {
				images = appendImage(images, pic.URL, pic.Src, pic.ImgSrc)
			}
			continue
		}
		var list []picRef
		if json.Unmarshal(raw, &list) == nil {
			for _, pic := range list {
				images = appendImage(images, pic.URL, pic.Src, pic.ImgSrc)
			}
		}
	}
	return images
}

func appendImage(images []string, candidates ...string) []string {
	for _, raw := range candidates {
		if u := normalizeImageURL(raw); u != "" {
			for _, existing := range images {
				if existing == u {
					return images
				}
			}
			return append(images, u)
		}
	}
	return images
}

func uniqueImages(images []string) []string {
	out := make([]string, 0, len(images))
	for _, raw := range images {
		out = appendImage(out, raw)
	}
	return out
}

func mergeImages(primary, extra []string) []string {
	out := uniqueImages(primary)
	for _, raw := range extra {
		out = appendImage(out, raw)
	}
	return out
}

func normalizeImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = httpsURL(raw)
	if i := strings.IndexByte(raw, '@'); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

func httpsURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	if strings.HasPrefix(raw, "http://") {
		rest := strings.TrimPrefix(raw, "http://")
		if strings.Contains(rest, "hdslb.com") || strings.Contains(rest, "bilibili.com") {
			return "https://" + rest
		}
	}
	return raw
}
