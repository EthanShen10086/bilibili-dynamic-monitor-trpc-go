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

const (
	chromeUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	chromeSecChUA   = `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`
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
	HTTP             *http.Client
	Buvid            string
	Buvid4           string
	Sessdata         string
	BiliJCT          string
	UserCookie       string
	extraJarOrigins  []*url.URL
	NoRiskRetry      bool
	SessionCooldown  time.Duration
	OnSessionPersist func(buvid3, buvid4 string)
	OnSessionEvent   func(event string, details map[string]any)
	Now              func() time.Time
	Metrics          Metrics

	mu                 sync.Mutex
	mixin              string
	expiry             time.Time
	bNut               string
	biliTicket         string
	ticketExpiry       time.Time
	spiExpiry          time.Time
	lastSessionRefresh time.Time
	sessionBooted      bool
}

func newBiliClient(buvid, sessdata string) *biliClient {
	now := time.Now()
	c := &biliClient{
		HTTP: &http.Client{
			Timeout:   15 * time.Second,
			Transport: newBiliTLSTransport(nil),
			Jar:       newCookieJar(),
		},
		Buvid:           strings.TrimSpace(buvid),
		Sessdata:        strings.TrimSpace(sessdata),
		SessionCooldown: defaultSessionRefreshCooldown,
		Now:             time.Now,
		bNut:            strconv.FormatInt(now.Unix(), 10),
	}
	c.syncJarCookies()
	return c
}

func (c *biliClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

type deferRisk352Key struct{}

func isAPICode352(err error) bool {
	var be *biliError
	return errors.As(err, &be) && be.Code == -352
}

func (c *biliClient) signed(ctx context.Context, raw string, params map[string]string, referer string) ([]byte, error) {
	c.ensureSession(ctx)
	// Anonymous -352 responses are classified only after the session-refresh
	// retry, so a self-healed -352 does not inflate the unrecovered hard-risk
	// counter that drives the Grafana Hard Risk alert.
	deferClassify := !c.NoRiskRetry
	reqCtx := ctx
	if deferClassify {
		reqCtx = context.WithValue(ctx, deferRisk352Key{}, true)
	}
	endpoint := biliEndpoint(raw)
	saw352 := false
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		mixin, err := c.wbi(reqCtx, attempt > 0)
		if err != nil {
			if saw352 {
				c.incRisk(endpoint, "-352")
			}
			return nil, err
		}
		query := signQuery(cloneParams(params), mixin, c.now())
		body, err := c.get(reqCtx, raw+"?"+query, referer)
		if err != nil {
			var be *biliError
			if isAPICode352(err) {
				saw352 = true
			}
			if !c.NoRiskRetry && errors.As(err, &be) && (be.Code == -352 || be.Code == -http.StatusPreconditionFailed) {
				c.onRiskEvent(ctx, strconv.Itoa(be.Code))
				if be.Code == -352 && attempt == 0 {
					last = err
					continue
				}
			}
			if saw352 && deferClassify {
				c.incRisk(endpoint, "-352")
			}
			return nil, err
		}
		if saw352 && deferClassify {
			c.incRisk(endpoint, "-352_recovered")
		}
		return body, nil
	}
	if saw352 && deferClassify {
		c.incRisk(endpoint, "-352")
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
	if !force && c.mixin != "" && c.now().Before(c.expiry) {
		mixin := c.mixin
		c.mu.Unlock()
		return mixin, nil
	}
	c.mu.Unlock()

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
	mixin := mixinKey(urlKey(nav.Data.WBI.Img), urlKey(nav.Data.WBI.Sub))
	c.mu.Lock()
	c.mixin = mixin
	c.expiry = c.now().Add(defaultWBITTL)
	c.mu.Unlock()
	return mixin, nil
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

func originForReferer(referer string) string {
	if strings.HasPrefix(referer, "https://www.bilibili.com") {
		return "https://www.bilibili.com"
	}
	return "https://space.bilibili.com"
}

func (c *biliClient) buildRequestWithMethod(ctx context.Context, method, raw, referer string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", chromeUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Origin", originForReferer(referer))
	req.Header.Set("Referer", referer)
	req.Header.Set("Sec-Ch-Ua", chromeSecChUA)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"macOS"`)
	req.Header.Set("Sec-Fetch-Site", "same-site")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	if c.HTTP != nil && c.HTTP.Jar != nil {
		c.syncJarCookies()
	} else if cookie := c.cookieHeader(); cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return req, nil
}

func biliEndpoint(raw string) string {
	switch {
	case strings.Contains(raw, "/x/web-interface/nav"):
		return "nav"
	case strings.Contains(raw, "/x/frontend/finger/spi"):
		return "finger_spi"
	case strings.Contains(raw, "/Ticket/GenWebTicket"):
		return "gen_web_ticket"
	case strings.Contains(raw, "/feed/space"):
		return "feed_space"
	case strings.Contains(raw, "/opus/detail"):
		return "opus_detail"
	case strings.Contains(raw, "/x/v2/reply/main"):
		return "reply_main"
	case strings.Contains(raw, "/x/passport-login/web/cookie/info"):
		return "cookie_info"
	case strings.Contains(raw, "/correspond/1/"):
		return "cookie_correspond"
	case strings.Contains(raw, "/x/passport-login/web/cookie/refresh"):
		return "cookie_refresh"
	case strings.Contains(raw, "/x/passport-login/web/confirm/refresh"):
		return "cookie_confirm_refresh"
	default:
		return "other"
	}
}

func isBiliRiskHTTPStatus(statusCode int) bool {
	return statusCode == http.StatusPreconditionFailed ||
		statusCode == http.StatusTooManyRequests ||
		statusCode == http.StatusForbidden
}

func isBiliRiskAPICode(code int) bool {
	switch code {
	case -352, -401, -412, -509, -799:
		return true
	default:
		return false
	}
}

func (c *biliClient) observeAPI(endpoint, outcome string, start time.Time) {
	if c.Metrics != nil {
		c.Metrics.ObserveBiliAPI(endpoint, outcome, c.now().Sub(start))
	}
}

func (c *biliClient) incRisk(endpoint, code string) {
	if c.Metrics != nil {
		c.Metrics.IncBiliRiskEvent(endpoint, code)
	}
}

func (c *biliClient) do(ctx context.Context, raw, referer string, checkCode bool) ([]byte, error) {
	return c.doMethod(ctx, http.MethodGet, raw, referer, checkCode)
}

func (c *biliClient) doFormPost(ctx context.Context, raw, referer string, form url.Values) ([]byte, []*http.Cookie, error) {
	endpoint := biliEndpoint(raw)
	start := c.now()
	encoded := form.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, raw, strings.NewReader(encoded))
	if err != nil {
		return nil, nil, err
	}
	c.applyBrowserHeaders(req, referer)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		c.observeAPI(endpoint, "network_error", start)
		return nil, nil, &biliError{Code: -1, Text: err.Error(), Retry: true}
	}
	defer closeBody(resp.Body)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		c.observeAPI(endpoint, "network_error", start)
		return nil, nil, &biliError{Code: -1, Text: err.Error(), Retry: true}
	}
	if err := c.checkHTTP(endpoint, resp.StatusCode, start); err != nil {
		return nil, nil, err
	}
	c.observeAPI(endpoint, "ok", start)
	return body, resp.Cookies(), nil
}

func (c *biliClient) applyBrowserHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", chromeUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Origin", originForReferer(referer))
	req.Header.Set("Referer", referer)
	req.Header.Set("Sec-Ch-Ua", chromeSecChUA)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"macOS"`)
	req.Header.Set("Sec-Fetch-Site", "same-site")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	if c.HTTP != nil && c.HTTP.Jar != nil {
		c.syncJarCookies()
	} else if cookie := c.cookieHeader(); cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
}

func (c *biliClient) doMethod(ctx context.Context, method, raw, referer string, checkCode bool) ([]byte, error) {
	endpoint := biliEndpoint(raw)
	start := c.now()
	req, err := c.buildRequestWithMethod(ctx, method, raw, referer)
	if err != nil {
		return nil, err
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		c.observeAPI(endpoint, "network_error", start)
		return nil, &biliError{Code: -1, Text: err.Error(), Retry: true}
	}
	defer closeBody(resp.Body)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		c.observeAPI(endpoint, "network_error", start)
		return nil, &biliError{Code: -1, Text: err.Error(), Retry: true}
	}
	if err := c.checkHTTP(endpoint, resp.StatusCode, start); err != nil {
		return nil, err
	}
	if !checkCode {
		c.observeAPI(endpoint, "ok", start)
		return body, nil
	}
	if err := c.checkAPI(ctx, endpoint, body, start); err != nil {
		return nil, err
	}
	c.observeAPI(endpoint, "ok", start)
	return body, nil
}

func (c *biliClient) checkHTTP(endpoint string, statusCode int, start time.Time) error {
	err := checkBiliHTTPStatus(statusCode)
	if err == nil {
		return nil
	}
	if isBiliRiskHTTPStatus(statusCode) {
		c.incRisk(endpoint, strconv.Itoa(statusCode))
		c.observeAPI(endpoint, "risk", start)
		return err
	}
	c.observeAPI(endpoint, "http_error", start)
	return err
}

func (c *biliClient) checkAPI(ctx context.Context, endpoint string, body []byte, start time.Time) error {
	err := checkBiliAPICode(body)
	if err == nil {
		return nil
	}
	var be *biliError
	if errors.As(err, &be) && isBiliRiskAPICode(be.Code) {
		deferred := ctx.Value(deferRisk352Key{}) == true
		if !deferred || be.Code != -352 {
			c.incRisk(endpoint, strconv.Itoa(be.Code))
		}
		c.observeAPI(endpoint, "risk", start)
		return err
	}
	c.observeAPI(endpoint, "api_error", start)
	return err
}

func checkBiliHTTPStatus(statusCode int) error {
	if isBiliRiskHTTPStatus(statusCode) {
		return &biliError{Code: -statusCode, Text: "B 站暂时拒绝了请求", Retry: true, Kind: "rate_limit"}
	}
	if statusCode < 200 || statusCode >= 300 {
		return &biliError{Code: statusCode, Text: fmt.Sprintf("B 站 HTTP %d", statusCode), Retry: statusCode >= 500}
	}
	return nil
}

func checkBiliAPICode(body []byte) error {
	var code struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &code) != nil {
		return &biliError{Code: -1, Text: "B 站返回无法解析", Retry: true}
	}
	if code.Code == 0 {
		return nil
	}
	rateLimited := isBiliRiskAPICode(code.Code)
	kind := ""
	if rateLimited {
		kind = "rate_limit"
	}
	text := code.Message
	if text == "" {
		text = fmt.Sprintf("B 站返回 %d", code.Code)
	}
	return &biliError{Code: code.Code, Text: text, Retry: rateLimited, Kind: kind}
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
		c.incRisk("feed_space", "empty_feed")
		return nil, &biliError{Code: -1, Text: "动态列表是空的：B 站返回 code 0 且 items 为空", Retry: true, Kind: "empty_feed"}
	}
	posts, err := parseSpaceFeed(body)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		c.incRisk("feed_space", "empty_feed")
		return nil, &biliError{Code: -1, Text: "动态列表是空的：接口有条目但没有解析出动态", Retry: true, Kind: "empty_feed"}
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
	c.ensureSession(ctx)
	body, err := c.get(ctx, fmt.Sprintf("https://api.bilibili.com/x/v2/reply/main?type=%d&oid=%s&mode=3&ps=1", commentType, url.QueryEscape(commentID)), "https://www.bilibili.com/")
	if err != nil {
		return pinInfo{}, false, err
	}
	return parsePinResponse(body)
}

// CheckCookieInfo performs a gentle read-only check of Bilibili's session
// health and refresh recommendation without logging any cookie values.
func (c *biliClient) CheckCookieInfo(ctx context.Context) (cookieInfoResult, error) {
	body, err := c.do(ctx, "https://passport.bilibili.com/x/passport-login/web/cookie/info", "https://www.bilibili.com/", false)
	if err != nil {
		return cookieInfoResult{}, err
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Refresh   bool  `json:"refresh"`
			Timestamp int64 `json:"timestamp"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return cookieInfoResult{}, err
	}
	return cookieInfoResult{Code: resp.Code, Refresh: resp.Data.Refresh, Timestamp: resp.Data.Timestamp}, nil
}
