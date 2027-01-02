package monitor

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	biliTicketHMACKey             = "XgwSnGZ1p"
	defaultSessionRefreshCooldown = 30 * time.Minute
	defaultWBITTL                 = 12 * time.Hour
	defaultSPITTL                 = 24 * time.Hour
	defaultTicketTTL              = 60 * time.Hour
	ticketRefreshLead             = 12 * time.Hour
)

var (
	biliAPIOriginURL      = &url.URL{Scheme: "https", Host: "api.bilibili.com", Path: "/"}
	biliWebOriginURL      = &url.URL{Scheme: "https", Host: "www.bilibili.com", Path: "/"}
	biliPassportOriginURL = &url.URL{Scheme: "https", Host: "passport.bilibili.com", Path: "/"}
)

func newCookieJar() http.CookieJar {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil
	}
	return jar
}

func genWebTicketSign(ts string) string {
	mac := hmac.New(sha256.New, []byte(biliTicketHMACKey))
	if _, err := mac.Write([]byte("ts" + ts)); err != nil {
		return ""
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func isFakeBuvid(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	if !strings.HasSuffix(s, "infoc") {
		return false
	}
	prefix := strings.TrimSuffix(s, "infoc")
	if prefix == "" || strings.Contains(prefix, "-") {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if prefix[i] < '0' || prefix[i] > '9' {
			return false
		}
	}
	return true
}

func parseCookieHeader(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			continue
		}
		out[k] = v
	}
	return out
}

func (c *biliClient) sessionCooldown() time.Duration {
	if c.SessionCooldown > 0 {
		return c.SessionCooldown
	}
	return defaultSessionRefreshCooldown
}

func (c *biliClient) mergedCookiesLocked() map[string]string {
	if c.bNut == "" {
		c.bNut = strconv.FormatInt(c.now().Unix(), 10)
	}
	cookies := make(map[string]string, 6)
	if c.Buvid != "" {
		cookies["buvid3"] = c.Buvid
		cookies["b_nut"] = c.bNut
	}
	if c.Buvid4 != "" {
		cookies["buvid4"] = c.Buvid4
	}
	if c.biliTicket != "" {
		cookies["bili_ticket"] = c.biliTicket
	}
	for k, v := range parseCookieHeader(c.UserCookie) {
		cookies[k] = v
	}
	if c.Sessdata != "" {
		cookies["SESSDATA"] = c.Sessdata
	}
	if c.BiliJCT != "" {
		cookies["bili_jct"] = c.BiliJCT
	}
	return cookies
}

func (c *biliClient) cookieHeader() string {
	c.mu.Lock()
	cookies := c.mergedCookiesLocked()
	c.mu.Unlock()
	if len(cookies) == 0 {
		return ""
	}
	keys := make([]string, 0, len(cookies))
	for k := range cookies {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+cookies[k])
	}
	return strings.Join(parts, "; ")
}

func (c *biliClient) syncJarCookies() {
	if c.HTTP == nil || c.HTTP.Jar == nil {
		return
	}
	existing := make(map[string]string)
	for _, ck := range c.HTTP.Jar.Cookies(biliAPIOriginURL) {
		existing[ck.Name] = ck.Value
	}
	c.mu.Lock()
	if v := existing["b_nut"]; v != "" {
		c.bNut = v
	}
	cookies := c.mergedCookiesLocked()
	c.mu.Unlock()
	if len(cookies) == 0 {
		return
	}
	list := make([]*http.Cookie, 0, len(cookies))
	for k, v := range cookies {
		if existing[k] == v {
			continue
		}
		list = append(list, &http.Cookie{
			Name:  k,
			Value: v,
			Path:  "/",
		})
	}
	if len(list) == 0 {
		return
	}
	c.HTTP.Jar.SetCookies(biliAPIOriginURL, list)
	c.HTTP.Jar.SetCookies(biliWebOriginURL, list)
	c.HTTP.Jar.SetCookies(biliPassportOriginURL, list)
	for _, origin := range c.extraJarOrigins {
		c.HTTP.Jar.SetCookies(origin, list)
	}
}

// UpdateAuthCookies atomically updates SESSDATA and bili_jct in memory and
// hot-reloads the isolated CookieJar across all Bilibili origins without restart.
func (c *biliClient) UpdateAuthCookies(sessdata, biliJCT string) {
	sessdata = strings.TrimSpace(sessdata)
	biliJCT = strings.TrimSpace(biliJCT)
	c.mu.Lock()
	if sessdata != "" {
		c.Sessdata = sessdata
	}
	if biliJCT != "" {
		c.BiliJCT = biliJCT
	}
	origins := append([]*url.URL{biliAPIOriginURL, biliWebOriginURL, biliPassportOriginURL}, c.extraJarOrigins...)
	c.mu.Unlock()
	if c.HTTP == nil || c.HTTP.Jar == nil {
		return
	}
	var updates []*http.Cookie
	if sessdata != "" {
		updates = append(updates,
			&http.Cookie{Name: "SESSDATA", Value: sessdata, Path: "/"},
			&http.Cookie{Name: "SESSDATA", Value: sessdata, Path: "/", Domain: ".bilibili.com"},
		)
	}
	if biliJCT != "" {
		updates = append(updates,
			&http.Cookie{Name: "bili_jct", Value: biliJCT, Path: "/"},
			&http.Cookie{Name: "bili_jct", Value: biliJCT, Path: "/", Domain: ".bilibili.com"},
		)
	}
	if len(updates) == 0 {
		return
	}
	for _, origin := range origins {
		c.HTTP.Jar.SetCookies(origin, updates)
	}
}

func (c *biliClient) userCSRF() string {
	c.mu.Lock()
	jct := c.BiliJCT
	raw := c.UserCookie
	c.mu.Unlock()
	if jct != "" {
		return jct
	}
	return parseCookieHeader(raw)["bili_jct"]
}

func (c *biliClient) ensureSession(ctx context.Context) {
	now := c.now()
	c.mu.Lock()
	if c.bNut == "" {
		c.bNut = strconv.FormatInt(now.Unix(), 10)
	}
	needSPI := c.Buvid == "" || isFakeBuvid(c.Buvid) || c.Buvid4 == "" || (!c.spiExpiry.IsZero() && !now.Before(c.spiExpiry))
	needTicket := c.biliTicket == "" || !now.Before(c.ticketExpiry)
	if !needSPI && !needTicket {
		c.mu.Unlock()
		c.syncJarCookies()
		return
	}
	if !c.lastSessionRefresh.IsZero() && now.Sub(c.lastSessionRefresh) < c.sessionCooldown() {
		c.mu.Unlock()
		c.syncJarCookies()
		return
	}
	c.lastSessionRefresh = now
	firstBoot := !c.sessionBooted
	c.mu.Unlock()

	reason := "ttl_refresh"
	if firstBoot {
		reason = "bootstrap"
	}
	c.refreshSessionWork(ctx, needSPI, needTicket, reason)
}

// proactiveRefresh renews the anonymous buvid3/buvid4/bili_ticket session when
// the AIMD risk governor detects a soft-risk spike, respecting the normal
// session refresh cooldown so Bilibili is not hammered.
func (c *biliClient) proactiveRefresh(ctx context.Context) {
	now := c.now()
	c.mu.Lock()
	if !c.lastSessionRefresh.IsZero() && now.Sub(c.lastSessionRefresh) < c.sessionCooldown() {
		c.mu.Unlock()
		return
	}
	c.lastSessionRefresh = now
	c.mu.Unlock()
	c.refreshSessionWork(ctx, true, true, "risk_governor")
}

func (c *biliClient) onRiskEvent(ctx context.Context, reason string) {
	now := c.now()
	c.mu.Lock()
	c.mixin = ""
	c.expiry = time.Time{}
	if !c.lastSessionRefresh.IsZero() && now.Sub(c.lastSessionRefresh) < c.sessionCooldown() {
		c.mu.Unlock()
		return
	}
	c.lastSessionRefresh = now
	c.mu.Unlock()

	c.refreshSessionWork(ctx, true, true, reason)
}

func (c *biliClient) refreshSessionWork(ctx context.Context, needSPI, needTicket bool, reason string) {
	var b3, b4 string
	var spiOK bool
	if needSPI {
		var err error
		b3, b4, err = c.fetchSPI(ctx)
		if err == nil && b3 != "" {
			spiOK = true
		}
	}

	var ticket, navImg, navSub string
	var ticketTTL time.Duration
	var ticketOK bool
	if needTicket {
		var err error
		ticket, ticketTTL, navImg, navSub, err = c.fetchWebTicket(ctx)
		if err == nil && ticket != "" {
			ticketOK = true
		}
	}

	now := c.now()
	c.mu.Lock()
	if spiOK {
		c.Buvid = b3
		if b4 != "" {
			c.Buvid4 = b4
		}
		c.spiExpiry = now.Add(defaultSPITTL)
	}
	if ticketOK {
		c.biliTicket = ticket
		c.ticketExpiry = now.Add(effectiveTicketTTL(ticketTTL))
		if c.mixin == "" && navImg != "" && navSub != "" {
			c.mixin = mixinKey(urlKey(navImg), urlKey(navSub))
			c.expiry = now.Add(defaultWBITTL)
		}
	}
	firstBoot := !c.sessionBooted
	c.sessionBooted = true
	hasB3 := c.Buvid != "" && !isFakeBuvid(c.Buvid)
	hasB4 := c.Buvid4 != ""
	hasTicket := c.biliTicket != ""
	persistedB3, persistedB4 := c.Buvid, c.Buvid4
	persistFn := c.OnSessionPersist
	eventFn := c.OnSessionEvent
	c.mu.Unlock()

	c.syncJarCookies()
	if spiOK && persistFn != nil {
		persistFn(persistedB3, persistedB4)
	}
	if eventFn != nil {
		eventName := "session_refreshed"
		if firstBoot {
			eventName = "session_bootstrapped"
		}
		eventFn(eventName, map[string]any{
			"reason":             reason,
			"has_buvid3":         hasB3,
			"has_buvid4":         hasB4,
			"has_ticket":         hasTicket,
			"ticket_ttl_seconds": int(ticketTTL / time.Second),
		})
	}
}

func effectiveTicketTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return defaultTicketTTL
	}
	if ttl > ticketRefreshLead*2 {
		return ttl - ticketRefreshLead
	}
	return ttl * 4 / 5
}

func (c *biliClient) fetchSPI(ctx context.Context) (string, string, error) {
	body, err := c.doMethod(ctx, http.MethodGet, "https://api.bilibili.com/x/frontend/finger/spi", "https://www.bilibili.com/", true)
	if err != nil {
		return "", "", err
	}
	var resp struct {
		Data struct {
			B3 string `json:"b_3"`
			B4 string `json:"b_4"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", "", err
	}
	return strings.TrimSpace(resp.Data.B3), strings.TrimSpace(resp.Data.B4), nil
}

func (c *biliClient) fetchWebTicket(ctx context.Context) (ticket string, ttl time.Duration, navImg, navSub string, err error) {
	ts := strconv.FormatInt(c.now().Unix(), 10)
	params := url.Values{}
	params.Set("key_id", "ec02")
	params.Set("hexsign", genWebTicketSign(ts))
	params.Set("context[ts]", ts)
	params.Set("csrf", c.userCSRF())
	raw := fmt.Sprintf("https://api.bilibili.com/bapis/bilibili.api.ticket.v1.Ticket/GenWebTicket?%s", params.Encode())
	body, err := c.doMethod(ctx, http.MethodPost, raw, "https://www.bilibili.com/", true)
	if err != nil {
		return "", 0, "", "", err
	}
	var resp struct {
		Data struct {
			Ticket string `json:"ticket"`
			TTL    int64  `json:"ttl"`
			Nav    struct {
				Img string `json:"img"`
				Sub string `json:"sub"`
			} `json:"nav"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", 0, "", "", err
	}
	if resp.Data.TTL > 0 {
		ttl = time.Duration(resp.Data.TTL) * time.Second
	}
	return strings.TrimSpace(resp.Data.Ticket), ttl, strings.TrimSpace(resp.Data.Nav.Img), strings.TrimSpace(resp.Data.Nav.Sub), nil
}
