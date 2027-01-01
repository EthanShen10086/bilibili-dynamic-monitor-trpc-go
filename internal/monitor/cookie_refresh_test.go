package monitor

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCorrespondPathEncryptAndDecryptRoundTrip(t *testing.T) {
	t.Parallel()
	const ts int64 = 1735689600123

	// 1. Official embedded public key produces valid 1024-bit RSA-OAEP hex output.
	cp1, err := CorrespondPath(ts)
	if err != nil {
		t.Fatalf("CorrespondPath with official key failed: %v", err)
	}
	cp2, err := CorrespondPath(ts)
	if err != nil {
		t.Fatalf("second CorrespondPath failed: %v", err)
	}
	if len(cp1) != 256 {
		t.Fatalf("expected 256 hex chars for 1024-bit key, got %d", len(cp1))
	}
	if _, err := hex.DecodeString(cp1); err != nil {
		t.Fatalf("correspondPath not valid hex: %v", err)
	}
	if cp1 == cp2 {
		t.Fatal("RSA-OAEP should produce randomized ciphertexts")
	}

	// 2. Full encryption + decryption round-trip with generated keypair.
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	encoded, err := correspondPathWithKey(&priv.PublicKey, ts)
	if err != nil {
		t.Fatalf("correspondPathWithKey failed: %v", err)
	}
	raw, err := hex.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode hex: %v", err)
	}
	plain, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, priv, raw, nil)
	if err != nil {
		t.Fatalf("decrypt oaep: %v", err)
	}
	if string(plain) != "refresh_1735689600123" {
		t.Fatalf("unexpected decrypted payload: %q", string(plain))
	}
}

func TestAtomicUpdateEnvFilePreservesLinesAndMode0600(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	initial := "# Keep this comment\nFEISHU_WEBHOOK=https://example.invalid/hook/1\n\nBILIBILI_SESSDATA=old_sess\n# Another comment\n"
	if err := os.WriteFile(envPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial .env: %v", err)
	}

	err := atomicUpdateEnvFile(envPath, map[string]string{
		"BILIBILI_SESSDATA":      "new_sess",
		"BILIBILI_BILI_JCT":      "new_jct",
		"BILIBILI_REFRESH_TOKEN": "new_token",
	})
	if err != nil {
		t.Fatalf("atomicUpdateEnvFile: %v", err)
	}

	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatalf("stat .env: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode, got %o", info.Mode().Perm())
	}

	gotBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	got := string(gotBytes)
	for _, want := range []string{
		"# Keep this comment",
		"FEISHU_WEBHOOK=https://example.invalid/hook/1",
		"BILIBILI_SESSDATA=new_sess",
		"# Another comment",
		"BILIBILI_BILI_JCT=new_jct",
		"BILIBILI_REFRESH_TOKEN=new_token",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in updated .env:\n%s", want, got)
		}
	}
	if strings.Contains(got, "old_sess") {
		t.Fatalf("stale SESSDATA still present:\n%s", got)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != ".env" {
		t.Fatalf("unexpected leftover temp files in dir: %+v", entries)
	}
}

func TestCookieRefreshFullFlowAtomicEnvAndHotReload(t *testing.T) {
	t.Parallel()
	const (
		oldSess  = "old_sessdata_secret_111"
		oldJCT   = "old_bili_jct_secret_222"
		oldToken = "old_refresh_token_secret_333"
		mockCSRF = "mock_refresh_csrf_secret_444"
		newSess  = "new_sessdata_secret_555"
		newJCT   = "new_bili_jct_secret_666"
		newToken = "new_refresh_token_secret_777"
		testTS   = int64(1735689600999)
	)

	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}

	var stepOrder []string
	var confirmSawNewSess, confirmSawNewJCT bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/correspond/1/"):
			stepOrder = append(stepOrder, "correspond")
			ck, err := r.Cookie("SESSDATA")
			if err != nil || ck.Value != oldSess {
				http.Error(w, "missing old SESSDATA", http.StatusUnauthorized)
				return
			}
			encHex := strings.TrimPrefix(r.URL.Path, "/correspond/1/")
			raw, err := hex.DecodeString(encHex)
			if err != nil {
				http.Error(w, "bad hex", http.StatusBadRequest)
				return
			}
			plain, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, priv, raw, nil)
			if err != nil || string(plain) != "refresh_1735689600999" {
				http.Error(w, "bad correspond payload", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("<html><body><div id=\"1-name\">" + mockCSRF + "</div></body></html>"))

		case r.URL.Path == "/x/passport-login/web/cookie/refresh":
			stepOrder = append(stepOrder, "refresh")
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.Form.Get("csrf") != oldJCT || r.Form.Get("refresh_csrf") != mockCSRF ||
				r.Form.Get("source") != "main_web" || r.Form.Get("refresh_token") != oldToken {
				http.Error(w, "unexpected refresh form", http.StatusBadRequest)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SESSDATA", Value: newSess, Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "bili_jct", Value: newJCT, Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"code\":0,\"message\":\"0\",\"data\":{\"status\":0,\"message\":\"\",\"refresh_token\":\"" + newToken + "\"}}"))

		case r.URL.Path == "/x/passport-login/web/confirm/refresh":
			stepOrder = append(stepOrder, "confirm")
			if ck, err := r.Cookie("SESSDATA"); err == nil && ck.Value == newSess {
				confirmSawNewSess = true
			}
			if ck, err := r.Cookie("bili_jct"); err == nil && ck.Value == newJCT {
				confirmSawNewJCT = true
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.Form.Get("csrf") != newJCT || r.Form.Get("refresh_token") != oldToken {
				http.Error(w, "unexpected confirm form", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"code\":0,\"message\":\"0\"}"))

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}

	dir := t.TempDir()
	primaryEnv := filepath.Join(dir, "monitor.env")
	syncEnv := filepath.Join(dir, "transcript.env")
	if err := os.WriteFile(primaryEnv, []byte("# monitor env\nOTHER_KEY=keep_me\nBILIBILI_SESSDATA="+oldSess+"\nBILIBILI_BILI_JCT="+oldJCT+"\nBILIBILI_REFRESH_TOKEN="+oldToken+"\n"), 0o600); err != nil {
		t.Fatalf("write primary env: %v", err)
	}
	if err := os.WriteFile(syncEnv, []byte("# transcript env\nTRANSCRIPT_PORT=19049\nBILIBILI_SESSDATA="+oldSess+"\n"), 0o600); err != nil {
		t.Fatalf("write sync env: %v", err)
	}

	bc := newBiliClient("test-buvid3", oldSess)
	bc.BiliJCT = oldJCT
	bc.HTTP = &http.Client{Timeout: 5 * time.Second, Jar: newCookieJar()}
	bc.extraJarOrigins = []*url.URL{srvURL}
	bc.syncJarCookies()

	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	var events []map[string]any
	onEvent := func(event string, details map[string]any) {
		rec := map[string]any{"event": event, "details": sanitizeDetails(details)}
		events = append(events, rec)
	}

	refresher := newCookieRefresher(bc, primaryEnv, syncEnv, oldJCT, oldToken, func() time.Time { return now }, onEvent)
	refresher.webBaseURL = srv.URL
	refresher.passportBaseURL = srv.URL
	refresher.pubKey = &priv.PublicKey

	met := newRecordingMetrics()
	mgr := newAuthFallbackManager(bc, func(context.Context) (cookieInfoResult, error) {
		return cookieInfoResult{Code: 0, Refresh: true, Timestamp: testTS}, nil
	}, func() time.Time { return now }, onEvent)
	mgr.SetRefresher(refresher)
	mgr.SetMetrics(met)

	mgr.MaybeCheckHealth(context.Background())

	if strings.Join(stepOrder, ",") != "correspond,refresh,confirm" {
		t.Fatalf("unexpected step order: %v", stepOrder)
	}
	if !confirmSawNewSess || !confirmSawNewJCT {
		t.Fatalf("confirm/refresh did not receive hot-reloaded cookies: sess=%v jct=%v", confirmSawNewSess, confirmSawNewJCT)
	}
	if mgr.Status() != SessDataStatusValid {
		t.Fatalf("expected status valid (1) after refresh, got %d", mgr.Status())
	}
	if met.sessdataRefresh["ok"] != 1 {
		t.Fatalf("expected sessdata_refresh{result=ok}=1, got %+v", met.sessdataRefresh)
	}

	for _, tc := range []struct {
		path string
		want []string
	}{
		{
			path: primaryEnv,
			want: []string{"# monitor env", "OTHER_KEY=keep_me", "BILIBILI_SESSDATA=" + newSess, "BILIBILI_BILI_JCT=" + newJCT, "BILIBILI_REFRESH_TOKEN=" + newToken},
		},
		{
			path: syncEnv,
			want: []string{"# transcript env", "TRANSCRIPT_PORT=19049", "BILIBILI_SESSDATA=" + newSess},
		},
	} {
		info, err := os.Stat(tc.path)
		if err != nil {
			t.Fatalf("stat %s: %v", tc.path, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 for %s, got %o", tc.path, info.Mode().Perm())
		}
		raw, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatalf("read %s: %v", tc.path, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(string(raw), w) {
				t.Fatalf("missing %q in %s:\n%s", w, tc.path, string(raw))
			}
		}
	}

	for _, origin := range []*url.URL{biliAPIOriginURL, biliWebOriginURL, biliPassportOriginURL} {
		var sawSess, sawJCT bool
		for _, ck := range bc.HTTP.Jar.Cookies(origin) {
			if ck.Name == "SESSDATA" && ck.Value == newSess {
				sawSess = true
			}
			if ck.Name == "bili_jct" && ck.Value == newJCT {
				sawJCT = true
			}
		}
		if !sawSess || !sawJCT {
			t.Fatalf("origin %s missing hot-reloaded cookies (sess=%v jct=%v)", origin.Host, sawSess, sawJCT)
		}
	}

	evBytes, _ := json.Marshal(events)
	evText := string(evBytes)
	for _, secret := range []string{oldSess, oldJCT, oldToken, mockCSRF, newSess, newJCT, newToken} {
		if strings.Contains(evText, secret) {
			t.Fatalf("secret leaked in event log: %s", evText)
		}
	}
}

func TestCookieRefreshGracefulDegradationMissingCreds(t *testing.T) {
	t.Parallel()
	bc := newBiliClient("buvid", "sess_only")
	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	refresher := newCookieRefresher(bc, "", "", "", "", func() time.Time { return now }, nil)

	met := newRecordingMetrics()
	mgr := newAuthFallbackManager(bc, func(context.Context) (cookieInfoResult, error) {
		return cookieInfoResult{Code: 0, Refresh: true, Timestamp: now.UnixMilli()}, nil
	}, func() time.Time { return now }, nil)
	mgr.SetRefresher(refresher)
	mgr.SetMetrics(met)

	mgr.MaybeCheckHealth(context.Background())

	if mgr.Status() != SessDataStatusRefreshRecommended {
		t.Fatalf("expected status 2 (refresh_recommended), got %d", mgr.Status())
	}
	if met.sessdataRefresh["skipped_missing_creds"] != 1 {
		t.Fatalf("expected skipped_missing_creds=1, got %+v", met.sessdataRefresh)
	}
}

func TestCookieRefreshCooldownAndCircuitBreaker(t *testing.T) {
	t.Parallel()
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "upstream error SESSDATA=should_not_leak", http.StatusInternalServerError)
	}))
	defer srv.Close()

	bc := newBiliClient("buvid", "sess_1")
	bc.HTTP = &http.Client{Timeout: 5 * time.Second, Jar: newCookieJar()}

	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	var eventLog string
	refresher := newCookieRefresher(bc, "", "", "jct_1", "token_1", func() time.Time { return now }, func(event string, details map[string]any) {
		b, _ := json.Marshal(sanitizeDetails(details))
		eventLog += event + ":" + string(b) + "\n"
	})
	refresher.webBaseURL = srv.URL
	refresher.passportBaseURL = srv.URL

	outcome, err := refresher.Refresh(context.Background(), now.UnixMilli())
	if outcome != "failed" || err == nil {
		t.Fatalf("expected failed outcome, got %q err=%v", outcome, err)
	}
	if hits != 1 {
		t.Fatalf("expected 1 server hit, got %d", hits)
	}
	if strings.Contains(eventLog, "should_not_leak") {
		t.Fatalf("secret leaked in failure event: %s", eventLog)
	}

	now = now.Add(6 * time.Hour)
	outcome, err = refresher.Refresh(context.Background(), now.UnixMilli())
	if outcome != "circuit_open" || err != nil {
		t.Fatalf("expected circuit_open, got %q err=%v", outcome, err)
	}
	if hits != 1 {
		t.Fatalf("expected no additional server hits while circuit open, got %d", hits)
	}

	now = now.Add(7 * time.Hour)
	outcome, _ = refresher.Refresh(context.Background(), now.UnixMilli())
	if outcome != "failed" {
		t.Fatalf("expected retry attempt after 12h, got %q", outcome)
	}
	if hits != 2 {
		t.Fatalf("expected 2nd server hit after 12h cooldown, got %d", hits)
	}
}
