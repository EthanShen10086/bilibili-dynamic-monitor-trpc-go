package monitor

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultBiliWebBaseURL      = "https://www.bilibili.com"
	defaultBiliPassportBaseURL = "https://passport.bilibili.com"
	defaultCookieRefreshCool   = 12 * time.Hour
	defaultCookieRefreshOpen   = 12 * time.Hour

	// Official Bilibili web cookie refresh RSA-OAEP SHA-256 public key (SPKI PEM).
	biliCookieRefreshPubKeyPEM = "-----BEGIN PUBLIC KEY-----\n" +
		"MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDLgd2OAkcGVtoE3ThUREbio0Eg\n" +
		"Uc/prcajMKXvkCKFCWhJYJcLkcM2DKKcSeFpD/j6Boy538YXnR6VhcuUJOhH2x71\n" +
		"nzPjfdTcqMz7djHum0qPZA0AyCBDABUqCrfNgCiJ00Ra7GmRj+YCK1NJEuewlb40\n" +
		"JNrRuoEUXpabUzGB8QIDAQAB\n" +
		"-----END PUBLIC KEY-----\n"
)

var (
	refreshCSRFPattern  = regexp.MustCompile("(?is)<div\\s+[^>]*id=[\"']1-name[\"'][^>]*>\\s*([^<\\s]+)\\s*</div>")
	defaultBiliPubOnce  sync.Once
	defaultBiliPubKey   *rsa.PublicKey
	defaultBiliPubError error
)

type cookieRefresherIface interface {
	Refresh(ctx context.Context, timestampMs int64) (string, error)
}

type rotatedCookieCreds struct {
	SessData     string
	BiliJCT      string
	RefreshToken string
}

type cookieRefresher struct {
	client          *biliClient
	envPath         string
	syncEnvPath     string
	webBaseURL      string
	passportBaseURL string
	pubKey          *rsa.PublicKey
	nowFn           func() time.Time
	onEvent         func(event string, details map[string]any)
	minCooldown     time.Duration
	circuitDuration time.Duration

	mu               sync.Mutex
	biliJCT          string
	refreshToken     string
	lastAttempt      time.Time
	circuitOpenUntil time.Time
}

func newCookieRefresher(
	client *biliClient,
	envPath, syncEnvPath, biliJCT, refreshToken string,
	nowFn func() time.Time,
	onEvent func(event string, details map[string]any),
) *cookieRefresher {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &cookieRefresher{
		client:          client,
		envPath:         strings.TrimSpace(envPath),
		syncEnvPath:     strings.TrimSpace(syncEnvPath),
		webBaseURL:      defaultBiliWebBaseURL,
		passportBaseURL: defaultBiliPassportBaseURL,
		nowFn:           nowFn,
		onEvent:         onEvent,
		minCooldown:     defaultCookieRefreshCool,
		circuitDuration: defaultCookieRefreshOpen,
		biliJCT:         strings.TrimSpace(biliJCT),
		refreshToken:    strings.TrimSpace(refreshToken),
	}
}

func parseBiliRefreshPubKey() (*rsa.PublicKey, error) {
	defaultBiliPubOnce.Do(func() {
		block, _ := pem.Decode([]byte(biliCookieRefreshPubKeyPEM))
		if block == nil {
			defaultBiliPubError = errors.New("无法解析 B 站 cookie refresh 公钥 PEM")
			return
		}
		pubAny, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			defaultBiliPubError = fmt.Errorf("解析 B 站 cookie refresh 公钥失败: %w", err)
			return
		}
		pub, ok := pubAny.(*rsa.PublicKey)
		if !ok {
			defaultBiliPubError = errors.New("解析到的 B 站 cookie refresh 公钥不是 RSA 类型")
			return
		}
		defaultBiliPubKey = pub
	})
	return defaultBiliPubKey, defaultBiliPubError
}

// CorrespondPath generates Bilibili's RSA-OAEP SHA-256 encrypted correspondPath
// for web cookie refresh using the official public key.
func CorrespondPath(timestampMs int64) (string, error) {
	pub, err := parseBiliRefreshPubKey()
	if err != nil {
		return "", err
	}
	return correspondPathWithKey(pub, timestampMs)
}

func correspondPathWithKey(pub *rsa.PublicKey, timestampMs int64) (string, error) {
	if pub == nil {
		return "", errors.New("RSA 公钥为空")
	}
	msg := fmt.Sprintf("refresh_%d", timestampMs)
	encrypted, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, []byte(msg), nil)
	if err != nil {
		return "", fmt.Errorf("生成 correspondPath 失败: %w", err)
	}
	return hex.EncodeToString(encrypted), nil
}

func parseRefreshCSRF(html []byte) (string, error) {
	m := refreshCSRFPattern.FindSubmatch(html)
	if len(m) < 2 {
		return "", errors.New("未在 correspond 页面找到 refresh_csrf")
	}
	token := strings.TrimSpace(string(m[1]))
	if token == "" {
		return "", errors.New("correspond 页面 refresh_csrf 为空")
	}
	return token, nil
}

func (r *cookieRefresher) now() time.Time {
	if r != nil && r.nowFn != nil {
		return r.nowFn()
	}
	return time.Now()
}

func (r *cookieRefresher) emit(event string, details map[string]any) {
	if r != nil && r.onEvent != nil {
		r.onEvent(event, details)
	}
}

func (r *cookieRefresher) reserveAttempt(now time.Time) (oldJCT, oldToken, skipOutcome string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.biliJCT == "" || r.refreshToken == "" {
		return "", "", "skipped_missing_creds", false
	}
	if !r.circuitOpenUntil.IsZero() && now.Before(r.circuitOpenUntil) {
		return "", "", "circuit_open", false
	}
	if !r.lastAttempt.IsZero() && now.Sub(r.lastAttempt) < r.minCooldown {
		return "", "", "circuit_open", false
	}
	r.lastAttempt = now
	return r.biliJCT, r.refreshToken, "", true
}

// Refresh executes Bilibili's official 4-step web cookie refresh sequence,
// hot-reloads the isolated auth CookieJar in memory, and atomically persists
// rotated credentials back to .env (and optional sync .env).
func (r *cookieRefresher) Refresh(ctx context.Context, timestampMs int64) (string, error) {
	if r == nil || r.client == nil {
		return "skipped_missing_creds", nil
	}
	now := r.now()
	oldJCT, oldToken, skipOutcome, ok := r.reserveAttempt(now)
	if !ok {
		r.emit("sessdata_refresh_skipped", map[string]any{"reason": skipOutcome})
		return skipOutcome, nil
	}
	if timestampMs <= 0 {
		timestampMs = now.UnixMilli()
	}

	synced, err := r.executeRefresh(ctx, timestampMs, oldJCT, oldToken)
	if err != nil {
		r.mu.Lock()
		r.circuitOpenUntil = now.Add(r.circuitDuration)
		r.mu.Unlock()
		r.emit("sessdata_refresh_failed", map[string]any{"reason": safeLogReason(err)})
		return "failed", err
	}

	r.mu.Lock()
	r.circuitOpenUntil = time.Time{}
	r.mu.Unlock()
	r.emit("sessdata_refreshed", map[string]any{"synced_env": synced})
	return "ok", nil
}

func (r *cookieRefresher) executeRefresh(ctx context.Context, timestampMs int64, oldJCT, oldToken string) (bool, error) {
	cpath, err := r.buildCorrespondPath(timestampMs)
	if err != nil {
		return false, err
	}
	refreshCSRF, err := r.fetchRefreshCSRF(ctx, cpath)
	if err != nil {
		return false, err
	}
	rotated, err := r.postCookieRefresh(ctx, oldJCT, refreshCSRF, oldToken)
	if err != nil {
		return false, err
	}
	if err := r.persistPrimaryEnv(rotated); err != nil {
		return false, err
	}
	r.applyRotatedInMemory(rotated)
	synced := r.syncSecondaryEnv(rotated.SessData)
	if err := r.postConfirmRefresh(ctx, rotated.BiliJCT, oldToken); err != nil {
		r.emit("sessdata_confirm_refresh_warning", map[string]any{"reason": safeLogReason(err)})
	}
	return synced, nil
}

func (r *cookieRefresher) buildCorrespondPath(timestampMs int64) (string, error) {
	if r.pubKey != nil {
		return correspondPathWithKey(r.pubKey, timestampMs)
	}
	return CorrespondPath(timestampMs)
}

func (r *cookieRefresher) fetchRefreshCSRF(ctx context.Context, correspondPath string) (string, error) {
	rawURL := strings.TrimRight(r.webBaseURL, "/") + "/correspond/1/" + correspondPath
	body, err := r.client.do(ctx, rawURL, "https://www.bilibili.com/", false)
	if err != nil {
		return "", err
	}
	return parseRefreshCSRF(body)
}

func (r *cookieRefresher) postCookieRefresh(ctx context.Context, oldJCT, refreshCSRF, oldToken string) (rotatedCookieCreds, error) {
	rawURL := strings.TrimRight(r.passportBaseURL, "/") + "/x/passport-login/web/cookie/refresh"
	form := url.Values{
		"csrf":          {oldJCT},
		"refresh_csrf":  {refreshCSRF},
		"source":        {"main_web"},
		"refresh_token": {oldToken},
	}
	body, cookies, err := r.client.doFormPost(ctx, rawURL, "https://www.bilibili.com/", form)
	if err != nil {
		return rotatedCookieCreds{}, err
	}
	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Status       int    `json:"status"`
			Message      string `json:"message"`
			RefreshToken string `json:"refresh_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return rotatedCookieCreds{}, errors.New("cookie/refresh 响应无法解析")
	}
	if resp.Code != 0 {
		return rotatedCookieCreds{}, &biliError{Code: resp.Code, Text: fmt.Sprintf("cookie/refresh 返回 %d", resp.Code)}
	}
	rotated := extractRotatedCookies(cookies, oldJCT, resp.Data.RefreshToken)
	if rotated.SessData == "" {
		return rotatedCookieCreds{}, errors.New("cookie/refresh 未返回新的 SESSDATA")
	}
	if rotated.RefreshToken == "" {
		return rotatedCookieCreds{}, errors.New("cookie/refresh 未返回新的 refresh_token")
	}
	return rotated, nil
}

func extractRotatedCookies(cookies []*http.Cookie, fallbackJCT, newRefreshToken string) rotatedCookieCreds {
	out := rotatedCookieCreds{
		BiliJCT:      strings.TrimSpace(fallbackJCT),
		RefreshToken: strings.TrimSpace(newRefreshToken),
	}
	for _, ck := range cookies {
		switch ck.Name {
		case "SESSDATA":
			if v := strings.TrimSpace(ck.Value); v != "" {
				out.SessData = v
			}
		case "bili_jct":
			if v := strings.TrimSpace(ck.Value); v != "" {
				out.BiliJCT = v
			}
		}
	}
	return out
}

func (r *cookieRefresher) postConfirmRefresh(ctx context.Context, newJCT, oldToken string) error {
	rawURL := strings.TrimRight(r.passportBaseURL, "/") + "/x/passport-login/web/confirm/refresh"
	form := url.Values{
		"csrf":          {newJCT},
		"refresh_token": {oldToken},
	}
	body, _, err := r.client.doFormPost(ctx, rawURL, "https://www.bilibili.com/", form)
	if err != nil {
		return err
	}
	var resp struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return errors.New("confirm/refresh 响应无法解析")
	}
	if resp.Code != 0 {
		return &biliError{Code: resp.Code, Text: fmt.Sprintf("confirm/refresh 返回 %d", resp.Code)}
	}
	return nil
}

func (r *cookieRefresher) applyRotatedInMemory(rotated rotatedCookieCreds) {
	r.client.UpdateAuthCookies(rotated.SessData, rotated.BiliJCT)
	r.mu.Lock()
	r.biliJCT = rotated.BiliJCT
	r.refreshToken = rotated.RefreshToken
	r.mu.Unlock()
}

func (r *cookieRefresher) persistPrimaryEnv(rotated rotatedCookieCreds) error {
	if r.envPath == "" {
		return nil
	}
	return atomicUpdateEnvFile(r.envPath, map[string]string{
		"BILIBILI_SESSDATA":      rotated.SessData,
		"BILIBILI_BILI_JCT":      rotated.BiliJCT,
		"BILIBILI_REFRESH_TOKEN": rotated.RefreshToken,
	})
}

func (r *cookieRefresher) syncSecondaryEnv(newSessData string) bool {
	if r.syncEnvPath == "" || r.syncEnvPath == r.envPath {
		return false
	}
	if err := atomicUpdateEnvFile(r.syncEnvPath, map[string]string{
		"BILIBILI_SESSDATA": newSessData,
	}); err != nil {
		r.emit("sessdata_sync_env_failed", map[string]any{"reason": safeLogReason(err)})
		return false
	}
	return true
}

// atomicUpdateEnvFile updates or appends key=value pairs in a .env file using
// a 0600 temporary file in the same directory followed by os.Rename. Unrelated
// lines and comments are preserved verbatim, and no secret values are logged.
func atomicUpdateEnvFile(path string, updates map[string]string) error {
	if strings.TrimSpace(path) == "" || len(updates) == 0 {
		return nil
	}
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("读取 .env 失败")
	}
	content := renderUpdatedEnv(string(existing), updates)
	return writeFileAtomic0600(path, []byte(content))
}

func renderUpdatedEnv(existing string, updates map[string]string) string {
	var lines []string
	if existing != "" {
		trimmed := strings.TrimSuffix(existing, "\n")
		lines = strings.Split(trimmed, "\n")
	}
	written := make(map[string]bool, len(updates))
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			if k, _, ok := strings.Cut(trimmed, "="); ok {
				k = strings.TrimSpace(k)
				if newVal, match := updates[k]; match {
					out = append(out, k+"="+newVal)
					written[k] = true
					continue
				}
			}
		}
		out = append(out, line)
	}
	missing := make([]string, 0, len(updates))
	for k := range updates {
		if !written[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	for _, k := range missing {
		out = append(out, k+"="+updates[k])
	}
	return strings.Join(out, "\n") + "\n"
}

func writeFileAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".env.tmp-*")
	if err != nil {
		return errors.New("创建临时 .env 失败")
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		logClose(tmp.Close())
		removeTempEnv(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return errors.New("设置临时 .env 权限失败")
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return errors.New("写入临时 .env 失败")
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return errors.New("刷盘临时 .env 失败")
	}
	if err := tmp.Close(); err != nil {
		removeTempEnv(tmpPath)
		return errors.New("关闭临时 .env 失败")
	}
	if err := os.Rename(tmpPath, path); err != nil {
		removeTempEnv(tmpPath)
		return errors.New("原子替换 .env 失败")
	}
	return nil
}

func removeTempEnv(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("temp_env_remove_failed", "error", RedactSecrets(err.Error()))
	}
}
