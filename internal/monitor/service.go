package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Status is the process health snapshot served by tRPC-Go.
type Status struct {
	UpdatedAt        time.Time `json:"updated_at"`
	Mid              int64     `json:"mid"`
	Author           string    `json:"author"`
	CardName         string    `json:"card_name"`
	LastPoll         time.Time `json:"last_poll"`
	LastListOK       time.Time `json:"last_list_ok"`
	LastError        string    `json:"last_error"`
	Tracked          int       `json:"tracked"`
	Pending          int       `json:"pending"`
	DeadLetter       int       `json:"dead_letter"`
	BlindSpotSeconds float64   `json:"blind_spot_seconds"`
	LastOpus         string    `json:"last_opus"`
	LastText         string    `json:"last_text"`
	Pinned           string    `json:"pinned"`
	Webhook          bool      `json:"webhook_configured"`
	ImageUpload      bool      `json:"image_upload_configured"`
	Interval         int       `json:"interval_seconds"`
	WaitSeconds      int       `json:"wait_seconds"`
	NextPollAt       time.Time `json:"next_poll_at"`
	PID              int       `json:"pid"`
	Running          bool      `json:"running"`
	LastVideo        bool      `json:"last_video"`
	LastDuration     string    `json:"last_duration,omitempty"`
	EmptyListStreak  int       `json:"empty_list_streak,omitempty"`
	EmptyListSince   time.Time `json:"empty_list_since,omitempty"`
	MQEnabled        bool      `json:"mq_enabled"`
	MQConnected      bool      `json:"mq_connected"`
	MQStream         string    `json:"mq_stream,omitempty"`
}

type app struct {
	Config             Config
	Store              *store
	Source             source
	AuthFallback       *authFallbackManager
	Send               sender
	Transcript         transcriptSubmitter
	Metrics            Metrics
	Policy             *adaptivePolicy
	Governor           *riskGovernor
	Now                func() time.Time
	RandFloat          func() float64
	Delay              time.Duration
	AsyncDelivery      bool
	OutboxMaxAttempts  int
	OutboxBaseBackoff  time.Duration
	OutboxMaxBackoff   time.Duration
	OutboxSendTimeout  time.Duration
	OutboxPollInterval time.Duration
	PinTimeout         time.Duration

	outboxMu   sync.Mutex
	outboxWake chan struct{}
	mqBridge   *natsMQBridge

	mu    sync.Mutex
	state Status
}

func (a *app) setMetrics(m Metrics) {
	a.Metrics = m
	if bc, ok := a.Source.(*biliClient); ok {
		bc.Metrics = m
	}
	if a.AuthFallback != nil {
		a.AuthFallback.SetMetrics(m)
	}
	if f, ok := a.Send.(feishu); ok {
		f.Metrics = m
		a.Send = f
	}
	if m != nil {
		p := a.policy()
		m.SetAdaptiveInterval(p.Interval())
		m.SetPolicyAdvisory(policyAdvisoryNeedSessData, p.Advisory())
	}
}

func (a *app) policy() *adaptivePolicy {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Policy == nil {
		hasCookie := strings.TrimSpace(a.Config.SessData) != "" || strings.TrimSpace(a.Config.Cookie) != ""
		a.Policy = newAdaptivePolicy(a.Config.Interval, hasCookie)
	}
	return a.Policy
}

func (a *app) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func prepare(root string) (*app, error) {
	cfg, err := LoadConfig(root)
	if err != nil {
		return nil, err
	}
	st, err := openStore(cfg.SQLitePath)
	if err != nil {
		return nil, err
	}
	buvid, err := ensureBuvid(st)
	if err != nil {
		logClose(st.Close())
		return nil, err
	}
	buvid4, err := st.Meta("buvid4")
	if err != nil {
		logClose(st.Close())
		return nil, err
	}
	// Primary client is strictly anonymous (no SESSDATA / UserCookie).
	bc := newBiliClient(buvid, "")
	bc.Buvid4 = buvid4
	bc.syncJarCookies()
	bc.OnSessionPersist = func(b3, b4 string) {
		if b3 != "" {
			if setErr := st.SetMeta("buvid3", b3); setErr != nil {
				Event(cfg.Root, "session_persist_failed", map[string]any{"field": "buvid3"})
			}
		}
		if b4 != "" {
			if setErr := st.SetMeta("buvid4", b4); setErr != nil {
				Event(cfg.Root, "session_persist_failed", map[string]any{"field": "buvid4"})
			}
		}
	}
	bc.OnSessionEvent = func(event string, details map[string]any) {
		Event(cfg.Root, event, details)
	}

	var authSource source
	var checkCookie cookieInfoChecker
	var refresher cookieRefresherIface
	onAuthEvent := func(event string, details map[string]any) {
		Event(cfg.Root, event, details)
	}
	if cfg.SessData != "" || cfg.Cookie != "" {
		authBC := newBiliClient(buvid, cfg.SessData)
		authBC.Buvid4 = buvid4
		authBC.UserCookie = cfg.Cookie
		biliJCT := cfg.BiliJCT
		if biliJCT == "" {
			biliJCT = parseCookieHeader(cfg.Cookie)["bili_jct"]
		}
		authBC.BiliJCT = biliJCT
		authBC.NoRiskRetry = true
		authBC.syncJarCookies()
		authBC.OnSessionEvent = func(event string, details map[string]any) {
			Event(cfg.Root, "auth_"+event, details)
		}
		authSource = authBC
		checkCookie = authBC.CheckCookieInfo
		refresher = newCookieRefresher(
			authBC,
			filepath.Join(cfg.Root, ".env"),
			cfg.SyncEnvPath,
			biliJCT,
			cfg.RefreshToken,
			time.Now,
			onAuthEvent,
		)
	}

	authFallback := newAuthFallbackManager(authSource, checkCookie, time.Now, onAuthEvent)
	authFallback.SetRefresher(refresher)

	a := &app{
		Config:       cfg,
		Store:        st,
		Source:       bc,
		AuthFallback: authFallback,
		Send:         feishu{Webhook: cfg.Webhook, Secret: cfg.Secret, AppID: cfg.AppID, AppSecret: cfg.AppSecret, Cache: st},
		Now:          time.Now,
		Delay:        450 * time.Millisecond,
	}
	if cfg.TranscriptEnabled {
		a.Transcript = newTRPCTranscriptClient(cfg)
	}
	n, err := st.Count()
	if err != nil {
		logClose(st.Close())
		return nil, err
	}
	a.initState(cfg, st, n)
	return a, nil
}

func ensureBuvid(st *store) (string, error) {
	buvid, err := st.Meta("buvid3")
	if err != nil || buvid != "" {
		return buvid, err
	}
	buvid = fmt.Sprintf("%dinfoc", time.Now().UnixNano())
	if err := st.SetMeta("buvid3", buvid); err != nil {
		return "", err
	}
	return buvid, nil
}

func (a *app) initState(cfg Config, st *store, tracked int) {
	a.state = Status{
		UpdatedAt:   a.now(),
		Mid:         cfg.Mid,
		CardName:    cfg.Name(""),
		Tracked:     tracked,
		Webhook:     cfg.Webhook != "",
		ImageUpload: cfg.AppID != "" && cfg.AppSecret != "",
		Interval:    int(cfg.Interval / time.Second),
		WaitSeconds: int(cfg.Interval / time.Second),
		PID:         os.Getpid(),
		Running:     true,
		MQEnabled:   cfg.MQ.Enabled,
		MQStream:    cfg.MQ.Stream,
	}
	if n, err := st.Pending(); err == nil {
		a.state.Pending = n
	}
	if b, err := os.ReadFile(filepath.Join(cfg.Root, "var", "status.json")); err == nil {
		var prev Status
		if json.Unmarshal(b, &prev) == nil {
			a.state.Author = prev.Author
			a.state.LastOpus = prev.LastOpus
			a.state.LastText = prev.LastText
			a.state.Pinned = prev.Pinned
			a.state.LastListOK = prev.LastListOK
			a.state.LastVideo = prev.LastVideo
			a.state.LastDuration = prev.LastDuration
		}
	}
	applyLastVideoStatus(st, &a.state)
	a.persistLocked()
}

func (a *app) randUnit() float64 {
	if a.RandFloat != nil {
		return a.RandFloat()
	}
	return rand.Float64()
}

func (a *app) Loop(ctx context.Context) error {
	a.recoverOutboxOnStart()
	a.AsyncDelivery = true
	workerCtx, stopWorker := context.WithCancel(ctx)
	if a.Config.MQ.Enabled {
		bridge := newNATSMQBridge(a, a.Config.MQ)
		a.mqBridge = bridge
		bridge.Start(workerCtx)
		defer func() {
			bridge.Close()
			a.mqBridge = nil
		}()
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.runOutboxWorker(workerCtx)
	}()
	defer func() {
		stopWorker()
		wg.Wait()
	}()

	baseWait := time.Duration(0)
	sleepWait := time.Duration(0)
	for {
		if sleepWait > 0 {
			timer := time.NewTimer(sleepWait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
		err := a.Poll(ctx)
		baseWait = a.nextWait(err, baseWait)
		sleepWait = jitterWait(baseWait, err, a.randUnit())
		sleepWait = a.capRiskBackoffForFallback(err, sleepWait)
		sleepWait = a.capFailureWaitForBlindSpot(err, sleepWait)
		sleepWait = a.capGovernedSuccessWait(err, sleepWait)
		a.note(err, sleepWait)
		if ctx.Err() != nil {
			return nil
		}
	}
}

// capGovernedSuccessWait keeps the jittered quiet-hours / governor success
// interval from exceeding the 210s governed ceiling.
func (a *app) capGovernedSuccessWait(err error, wait time.Duration) time.Duration {
	if err != nil {
		return wait
	}
	if wait > maxGovernedInterval && a.effectivePollInterval() <= maxGovernedInterval {
		return maxGovernedInterval
	}
	return wait
}

// capFailureWaitForBlindSpot bounds the sleep after ANY failed poll (including
// empty_feed, whose cooldown may stretch to the quiet-hours/governor interval)
// so the retry starts before lastListOK + 300s - margin. Without it a 195-210s
// overnight interval followed by one failed poll could push the blind spot
// past the 5-minute ceiling.
func (a *app) capFailureWaitForBlindSpot(err error, wait time.Duration) time.Duration {
	if err == nil {
		return wait
	}
	a.mu.Lock()
	lastListOK := a.state.LastListOK
	a.mu.Unlock()
	return capRiskBackoffWait(wait, lastListOK, a.now())
}

// capRiskBackoffForFallback caps a hard-risk backoff sleep when a healthy
// SESSDATA fallback exists, so the exponential backoff (which can reach
// 4-5+ minutes) cannot push blind_spot_seconds past the 300s ceiling before
// the fallback gets another chance.
func (a *app) capRiskBackoffForFallback(err error, wait time.Duration) time.Duration {
	if err == nil || isEmptyFeedError(err) || !isAuthRiskError(err) {
		return wait
	}
	if a.AuthFallback == nil || !a.AuthFallback.RescueAvailable() {
		return wait
	}
	a.mu.Lock()
	lastListOK := a.state.LastListOK
	a.mu.Unlock()
	return capRiskBackoffWait(wait, lastListOK, a.now())
}

func (a *app) nextWait(err error, wait time.Duration) time.Duration {
	return nextBackoffWait(a.effectivePollInterval(), err, wait)
}

type pollHighlight struct {
	author string
	newest post
	pinned string
}

func (h *pollHighlight) record(item, current post) {
	if h.author == "" && current.Author != "" {
		h.author = current.Author
	}
	if item.Pinned && h.pinned == "" {
		h.pinned = firstNonEmpty(item.Summary, current.Summary)
	}
	if !item.Pinned && h.newest.ID == "" {
		h.newest = current
		if h.newest.Summary == "" {
			h.newest.Summary = item.Summary
		}
	}
}

func (h *pollHighlight) fallbackNewest(items []post) {
	if h.newest.ID != "" {
		return
	}
	for _, item := range items {
		if !item.Pinned {
			h.newest = item
			return
		}
	}
}

func (a *app) fetchList(ctx context.Context) ([]post, error) {
	items, err := a.Source.List(ctx, a.Config.Mid)
	if err != nil {
		if a.Metrics != nil {
			a.Metrics.IncPoll("anonymous", classifyPollOutcome(err))
		}
		Event(a.Config.Root, "list_failed", map[string]any{"reason": safeLogReason(err)})
		if isEmptyFeedError(err) {
			streak := a.bumpEmptyListStreak()
			if fbItems, ok := a.tryAuthFallback(ctx, streak); ok {
				a.clearEmptyListStreak()
				a.recordFeedOutcome(false)
				// The anonymous path was still soft/hard risk; count it for the governor.
				a.observeGovernor(ctx, true)
				Event(a.Config.Root, "list_ok", map[string]any{"count": len(fbItems), "source": "auth_fallback"})
				return fbItems, nil
			}
			a.recordFeedOutcome(true)
			a.observeGovernor(ctx, true)
		} else if isAuthRiskError(err) {
			a.observeGovernor(ctx, true)
			// Anonymous hard risk (-352 after the session-refresh retry, 412, ...)
			// must not fall straight into a multi-minute exponential backoff while a
			// healthy SESSDATA fallback is available. Try one guarded authenticated
			// list immediately, exactly like an empty_feed rescue.
			if fbItems, ok := a.tryRiskAuthFallback(ctx); ok {
				a.clearEmptyListStreak()
				a.recordFeedOutcome(false)
				// The anonymous path was still soft/hard risk; count it for the governor.
				a.observeGovernor(ctx, true)
				Event(a.Config.Root, "list_ok", map[string]any{"count": len(fbItems), "source": "auth_fallback", "reason": "risk_control"})
				return fbItems, nil
			}
		}
		return nil, err
	}
	if a.Metrics != nil {
		a.Metrics.IncPoll("anonymous", "ok")
	}
	a.clearEmptyListStreak()
	a.recordFeedOutcome(false)
	a.observeGovernor(ctx, false)
	Event(a.Config.Root, "list_ok", map[string]any{"count": len(items), "source": "anonymous"})
	return items, nil
}

func (a *app) tryAuthFallback(ctx context.Context, emptyStreak int) ([]post, bool) {
	if a.AuthFallback == nil || !a.AuthFallback.Enabled() {
		return nil, false
	}
	a.mu.Lock()
	lastListOK := a.state.LastListOK
	a.mu.Unlock()
	if !a.AuthFallback.ShouldTrigger(emptyStreak, lastListOK) {
		return nil, false
	}
	items, outcome, err := a.AuthFallback.TryList(ctx, a.Config.Mid)
	if err != nil || outcome != "ok" {
		if a.Metrics != nil {
			pollOutcome := classifyPollOutcome(err)
			if outcome == "empty_feed" {
				pollOutcome = "empty_feed"
			} else if outcome == "risk_blocked" {
				pollOutcome = "risk_control"
			}
			a.Metrics.IncPoll("auth_fallback", pollOutcome)
		}
		return nil, false
	}
	if a.Metrics != nil {
		a.Metrics.IncPoll("auth_fallback", "ok")
	}
	return items, true
}

// tryRiskAuthFallback attempts one SESSDATA fallback after an unrecovered
// anonymous hard-risk error. Account-safety guardrails (circuit breaker,
// cooldown, hourly budget) are still enforced by TryList. Unlike empty_feed,
// a single hard-risk failure is enough to trigger: the anonymous path has
// already exhausted its own session-refresh retry.
func (a *app) tryRiskAuthFallback(ctx context.Context) ([]post, bool) {
	if a.AuthFallback == nil || !a.AuthFallback.Enabled() || !a.AuthFallback.RescueAvailable() {
		return nil, false
	}
	items, outcome, err := a.AuthFallback.TryList(ctx, a.Config.Mid)
	if err != nil || outcome != "ok" {
		if a.Metrics != nil {
			pollOutcome := classifyPollOutcome(err)
			if outcome == "empty_feed" {
				pollOutcome = "empty_feed"
			} else if outcome == "risk_blocked" {
				pollOutcome = "risk_control"
			}
			a.Metrics.IncPoll("auth_fallback", pollOutcome)
		}
		return nil, false
	}
	if a.Metrics != nil {
		a.Metrics.IncPoll("auth_fallback", "ok")
	}
	return items, true
}

func (a *app) recordFeedOutcome(emptyFeed bool) {
	p := a.policy()
	ch, changed := p.Record(emptyFeed)
	if a.Metrics != nil {
		a.Metrics.SetAdaptiveInterval(p.Interval())
		a.Metrics.SetPolicyAdvisory(policyAdvisoryNeedSessData, ch.Advisory)
	}
	if changed {
		Event(a.Config.Root, "policy_adjusted", map[string]any{
			"reason":           ch.Reason,
			"empty_feed_ratio": ch.EmptyFeedRatio,
			"from_seconds":     ch.FromSeconds,
			"to_seconds":       ch.ToSeconds,
			"has_cookie":       ch.HasCookie,
		})
	}
}

func (a *app) Poll(ctx context.Context) error {
	start := a.now()
	defer func() {
		if a.Metrics != nil {
			a.Metrics.ObservePollDuration(a.now().Sub(start))
		}
	}()
	if err := a.keepOldOnce(); err != nil {
		return err
	}
	if a.AuthFallback != nil {
		a.AuthFallback.MaybeCheckHealth(ctx)
	}
	items, listErr := a.fetchList(ctx)
	boot, err := a.Store.Meta("bootstrapped")
	if err != nil {
		return err
	}
	first := boot != "1"
	var hi pollHighlight
	pollErr := listErr
	seen := make(map[string]struct{}, len(items))
	for i, item := range items {
		if item.ID != "" {
			if _, dup := seen[item.ID]; dup {
				continue
			}
			seen[item.ID] = struct{}{}
		}
		current, err := a.syncOne(ctx, item, i, first)
		if err != nil {
			if pollErr == nil {
				pollErr = err
			}
			continue
		}
		hi.record(item, current)
	}
	hi.fallbackNewest(items)
	if first && listErr == nil {
		if err := a.Store.SetMeta("bootstrapped", "1"); err != nil {
			return err
		}
	}
	if err := a.releaseRecent(ctx); err != nil {
		return err
	}
	n, err := a.Store.Count()
	if err != nil {
		return err
	}
	a.updatePollState(n, listErr == nil, hi)
	if err := a.flush(ctx); err != nil {
		return err
	}
	return pollErr
}

func (a *app) updatePollState(tracked int, listOK bool, hi pollHighlight) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Tracked = tracked
	if !listOK {
		applyLastVideoStatus(a.Store, &a.state)
		return
	}
	newest := enrichPostFromStore(a.Store, hi.newest)
	a.state.Author = hi.author
	a.state.CardName = a.Config.Name(hi.author)
	a.state.LastOpus = newest.ID
	a.state.LastText = firstNonEmpty(newest.Summary, newest.Text)
	a.state.Pinned = hi.pinned
	a.state.LastListOK = a.now()
	a.state.LastVideo = newest.Video
	a.state.LastDuration = ""
	if newest.Video {
		a.state.LastDuration = videoDurationLabel(newest)
	}
}

func (a *app) bumpEmptyListStreak() int {
	a.mu.Lock()
	if a.state.EmptyListStreak == 0 {
		a.state.EmptyListSince = a.now()
	}
	a.state.EmptyListStreak++
	streak := a.state.EmptyListStreak
	since := a.state.EmptyListSince
	logStreak := streak == 1 || streak%10 == 0
	a.mu.Unlock()
	if logStreak {
		Event(a.Config.Root, "empty_list_streak", map[string]any{
			"streak": streak,
			"since":  since.UTC().Format(time.RFC3339),
		})
	}
	return streak
}

func (a *app) clearEmptyListStreak() {
	a.mu.Lock()
	a.state.EmptyListStreak = 0
	a.state.EmptyListSince = time.Time{}
	a.mu.Unlock()
}

func (a *app) keepOldOnce() error {
	done, err := a.Store.Meta("recent_kept")
	if err != nil || done == "1" {
		return err
	}
	if err := a.Store.KeepOld(a.now().Add(-24 * time.Hour).Unix()); err != nil {
		return err
	}
	return a.Store.SetMeta("recent_kept", "1")
}

func (a *app) releaseRecent(context.Context) error {
	pending, err := a.Store.UnsentSince(a.now().Add(-24 * time.Hour).Unix())
	if err != nil {
		return err
	}
	for _, item := range pending {
		if err := a.enqueue("new", item, post{}); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) syncOne(ctx context.Context, item post, index int, first bool) (post, error) {
	known, ok, err := a.Store.Get(item.ID)
	if err != nil {
		return post{}, err
	}
	if ok {
		if err := a.backfillKnown(&known, item); err != nil {
			return post{}, err
		}
	}
	refresh := index < a.Config.DetailRefreshCount && ok && a.now().Sub(known.DetailAt) >= a.Config.DetailRefreshEvery
	unchanged := listSummaryUnchanged(ok, known, item)
	pinDue := index < a.Config.PinCheckCount && known.CommentID != "" && a.now().Sub(known.PinChecked) >= a.Config.DetailRefreshEvery
	if unchanged && !refresh && !pinDue {
		return known.post, nil
	}
	if unchanged && !refresh && pinDue {
		return a.syncPin(ctx, known, first)
	}
	if item.Ready && (!ok || refresh || item.Summary != known.Summary) {
		return a.syncReadyItem(ctx, item, known, ok, first)
	}
	return a.syncDetailItem(ctx, item, known, ok, first)
}

func (a *app) backfillKnown(known *row, item post) error {
	filled, syncNotifiedHash := backfillTimeAndVideo(known, item)
	metaFilled, metaSync := backfillMetadata(known, item)
	filled = filled || metaFilled
	syncNotifiedHash = syncNotifiedHash || metaSync

	fwdMigrated, fwdSync := migrateLegacyForwardPost(known, item)
	filled = filled || fwdMigrated
	syncNotifiedHash = syncNotifiedHash || fwdSync

	// 旧转发动态已由 migrateLegacyForwardPost 归一配图；其他类型仍增量合并列表配图。
	if !fwdMigrated {
		if merged := mergeImages(known.Images, item.Images); len(merged) != len(known.Images) {
			known.Images = merged
			filled = true
			syncNotifiedHash = true
		}
	}
	if !filled {
		return nil
	}
	newHash := fingerprint(known.post)
	if newHash != known.Hash {
		known.Hash = newHash
		if syncNotifiedHash && known.NotifiedHash != "" {
			known.NotifiedHash = newHash
		}
	}
	return a.Store.Save(*known)
}

func backfillTimeAndVideo(known *row, item post) (filled, syncNotifiedHash bool) {
	if known.PubTS == 0 && item.PubTS > 0 {
		known.PubTS = item.PubTS
		if strings.TrimSpace(item.PubLabel) != "" {
			known.PubLabel = item.PubLabel
		}
		filled, syncNotifiedHash = true, true
	} else if known.PubTS > 0 && strings.TrimSpace(item.PubLabel) != "" && item.PubLabel != known.PubLabel {
		known.PubLabel = item.PubLabel
		filled = true
	}
	if !item.Video {
		return filled, syncNotifiedHash
	}
	if !known.Video {
		known.Video = true
		filled, syncNotifiedHash = true, true
	}
	if known.Bvid == "" {
		if bvid := videoBVID(item); bvid != "" {
			known.Bvid = bvid
			filled = true
		}
	}
	if known.Duration == 0 && item.Duration > 0 {
		known.Duration = item.Duration
		filled, syncNotifiedHash = true, true
	}
	if known.DurationText == "" && strings.TrimSpace(item.DurationText) != "" {
		known.DurationText = strings.TrimSpace(item.DurationText)
		filled = true
	}
	return filled, syncNotifiedHash
}

func backfillMetadata(known *row, item post) (filled, syncNotifiedHash bool) {
	if known.Jump == "" && item.Jump != "" {
		known.Jump = item.Jump
		filled, syncNotifiedHash = true, true
	}
	if item.Video && item.Jump != "" && known.Jump != item.Jump && strings.Contains(item.Jump, "/video/") {
		known.Jump = item.Jump
		filled, syncNotifiedHash = true, true
	}
	if item.Charging && !known.Charging {
		known.Charging = true
		filled, syncNotifiedHash = true, true
	}
	if known.ChargingHint == "" && item.ChargingHint != "" {
		known.ChargingHint = item.ChargingHint
		filled = true
	}
	if known.Kind == "" && item.Kind != "" {
		known.Kind = item.Kind
		filled = true
	}
	// 附加卡片与原动态摘要不参与 fingerprint：升级回填或预约人数变化都只静默更新，不发编辑通知。
	if item.Additional != "" && known.Additional != item.Additional {
		known.Additional = item.Additional
		filled = true
	}
	if known.Orig == "" && item.Orig != "" && item.Kind != postKindForward {
		known.Orig = item.Orig
		filled = true
	}
	if known.CommentID == "" && item.CommentID != "" {
		known.CommentType = item.CommentType
		known.CommentID = item.CommentID
		filled = true
	}
	return filled, syncNotifiedHash
}

func (a *app) syncReadyItem(ctx context.Context, item post, known row, ok, first bool) (post, error) {
	if err := a.pause(ctx); err != nil {
		return post{}, err
	}
	if ok && item.CommentID == "" && known.CommentID != "" {
		item.CommentType = known.CommentType
		item.CommentID = known.CommentID
	}
	if err := a.fillPin(ctx, &item); err != nil {
		Event(a.Config.Root, "pin_degraded", map[string]any{"opus_id": item.ID, "reason": safeLogReason(err)})
	}
	return a.storePost(item, known, ok, first, true)
}

func (a *app) syncDetailItem(ctx context.Context, item post, known row, ok, first bool) (post, error) {
	if err := a.pause(ctx); err != nil {
		return post{}, err
	}
	current, err := a.Source.Detail(ctx, item.ID)
	if err != nil {
		return post{}, err
	}
	mergeDetailWithList(&current, item)
	if err := a.fillPin(ctx, &current); err != nil {
		Event(a.Config.Root, "pin_degraded", map[string]any{"opus_id": current.ID, "reason": safeLogReason(err)})
	}
	return a.storePost(current, known, ok, first, true)
}

func mergeDetailWithList(current *post, item post) {
	if item.Summary != "" {
		current.Summary = item.Summary
	}
	current.Images = mergeImages(current.Images, item.Images)
	if item.Video {
		current.Video = true
		if current.Duration == 0 {
			current.Duration = item.Duration
		}
		if current.Bvid == "" {
			current.Bvid = item.Bvid
		}
	}
	current.Bvid = firstNonEmpty(current.Bvid, bvidFromLink(current.Jump), item.Bvid)
	if item.Charging {
		current.Charging = true
	}
	current.ChargingHint = firstNonEmpty(current.ChargingHint, item.ChargingHint)
	current.Kind = firstNonEmpty(current.Kind, item.Kind)
	// 详情接口没有附加卡片或原动态摘要时，保留列表接口解析出的值。
	current.Additional = firstNonEmpty(current.Additional, item.Additional)
	current.Orig = firstNonEmpty(current.Orig, item.Orig)
	current.Text = firstNonEmpty(current.Text, item.Text)
	if current.Summary == "" && current.Charging {
		current.Summary = "【充电专属】"
	}
	current.Pinned = item.Pinned
	if item.PubTS > 0 {
		current.PubTS = item.PubTS
	}
	if strings.TrimSpace(item.PubLabel) != "" {
		current.PubLabel = item.PubLabel
	}
	if item.Jump != "" {
		current.Jump = item.Jump
	}
}

func (a *app) syncPin(ctx context.Context, known row, first bool) (post, error) {
	if err := a.pause(ctx); err != nil {
		return post{}, err
	}
	current := known.post
	if err := a.fillPin(ctx, &current); err != nil {
		return post{}, err
	}
	return a.storePost(current, known, true, first, false)
}

func (a *app) pause(ctx context.Context) error {
	if a.Delay <= 0 {
		return nil
	}
	timer := time.NewTimer(jitterDuration(a.Delay, pauseJitterFraction, a.randUnit()))
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (a *app) fillPin(ctx context.Context, current *post) error {
	pinCtx, cancel := context.WithTimeout(ctx, a.pinTimeout())
	defer cancel()
	info, ok, err := a.Source.Pin(pinCtx, current.CommentType, current.CommentID)
	if err != nil {
		return err
	}
	current.PinRPID, current.PinUser, current.PinText = "", "", ""
	current.PinLikes, current.PinReplies, current.PinAt = 0, 0, 0
	if !ok {
		return nil
	}
	current.PinRPID = info.RPID
	current.PinUser = info.User
	current.PinText = info.Text
	current.PinLikes = info.Likes
	current.PinReplies = info.Replies
	current.PinAt = info.At
	return nil
}

func (a *app) storePost(current post, known row, existed, first, detailRefreshed bool) (post, error) {
	now := a.now()
	detailAt := now
	if existed && !detailRefreshed {
		detailAt = known.DetailAt
	}
	saved := row{post: current, Hash: fingerprint(current), DetailAt: detailAt, PinChecked: now}
	if !existed {
		return a.storeNewPost(saved, now, first)
	}
	return a.storeExistingPost(saved, known, first)
}

func (a *app) storeNewPost(saved row, now time.Time, first bool) (post, error) {
	current := saved.post
	agedPin := current.Pinned && current.PubTS > 0 && now.Unix()-current.PubTS > 48*3600
	age := now.Unix() - current.PubTS
	recent := current.PubTS > 0 && age >= 0 && age <= 24*3600
	if (first && !recent) || agedPin {
		saved.NotifiedHash = saved.Hash
		saved.PinNotified = current.PinRPID
		saved.Delivered = true
		return current, a.Store.Save(saved)
	}
	if err := a.Store.Save(saved); err != nil {
		return post{}, err
	}
	if err := a.enqueue("new", current, post{}); err != nil {
		return post{}, err
	}
	if current.PinRPID != "" {
		return current, a.enqueue("pin", current, post{})
	}
	return current, nil
}

func (a *app) storeExistingPost(saved, known row, first bool) (post, error) {
	current := saved.post
	saved.NotifiedHash = known.NotifiedHash
	saved.PinNotified = known.PinNotified
	saved.Delivered = known.Delivered
	// 本次响应没有带附加卡片或原动态摘要时，不抹掉已记录的值。
	if current.Additional == "" && known.Additional != "" {
		current.Additional = known.Additional
		saved.Additional = known.Additional
	}
	if current.Orig == "" && known.Orig != "" {
		current.Orig = known.Orig
		saved.Orig = known.Orig
	}
	textChanged := contentChanged(current, known.post)
	pinChanged := current.PinRPID != "" && current.PinRPID != known.PinNotified
	if !textChanged && !pinChanged {
		return current, a.Store.Save(saved)
	}
	if err := a.Store.Save(saved); err != nil {
		return post{}, err
	}
	if textChanged {
		kind := "edit"
		if known.NotifiedHash == "" {
			kind = "new"
		}
		if err := a.enqueue(kind, current, known.post); err != nil {
			return post{}, err
		}
	}
	if pinChanged && !first {
		if err := a.enqueue("pin", current, post{}); err != nil {
			return post{}, err
		}
	}
	return current, nil
}

func (a *app) flush(ctx context.Context) error {
	if a.AsyncDelivery {
		a.refreshOutboxMetrics()
		a.signalOutbox()
		return nil
	}
	return a.drainOutboxOnce(ctx)
}

func (a *app) enqueue(kind string, current, previous post) error {
	if err := a.Store.EnqueueOutbox(kind, current, previous, a.now(), a.outboxMaxAttempts()); err != nil {
		return err
	}
	a.refreshOutboxMetrics()
	a.signalOutbox()
	Event(a.Config.Root, "card_queued", map[string]any{"opus_id": current.ID, "kind": kind})
	if kind == "new" {
		a.maybeSubmitTranscript(current)
	}
	return nil
}

func (a *app) note(err error, wait time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.state.UpdatedAt = now
	a.state.LastPoll = now
	a.state.Interval = int(a.Config.Interval / time.Second)
	a.state.Webhook = a.Config.Webhook != ""
	a.state.ImageUpload = a.Config.AppID != "" && a.Config.AppSecret != ""
	a.state.MQEnabled = a.Config.MQ.Enabled
	a.state.MQStream = a.Config.MQ.Stream
	a.state.MQConnected = a.mqBridge != nil && a.mqBridge.Connected()
	if a.Store != nil {
		if pending, delivering, deadLetter, cntErr := a.Store.OutboxCounts(); cntErr == nil {
			a.state.Pending = pending + delivering
			a.state.DeadLetter = deadLetter
		}
	}
	if !a.state.LastListOK.IsZero() {
		gap := now.Sub(a.state.LastListOK).Seconds()
		if gap < 0 {
			gap = 0
		}
		a.state.BlindSpotSeconds = gap
	} else {
		a.state.BlindSpotSeconds = 0
	}
	if wait <= 0 {
		wait = a.Config.Interval
	}
	a.state.WaitSeconds = int(wait / time.Second)
	a.state.NextPollAt = now.Add(wait)
	if err != nil {
		// /status 会公开 last_error，写入前先脱敏，避免下游报错里夹带的密钥/Webhook 泄露。
		a.state.LastError = safeLogString(err.Error())
	} else {
		a.state.LastError = ""
	}
	if a.Metrics != nil {
		baseInterval := a.Config.Interval
		if a.Policy != nil {
			baseInterval = a.Policy.Interval()
		}
		if err != nil && wait > baseInterval {
			a.Metrics.SetBiliRiskBackoff(wait)
		} else {
			a.Metrics.SetBiliRiskBackoff(0)
		}
		a.Metrics.SetOutboxDepth(outboxStatusPending, a.state.Pending)
		a.Metrics.SetOutboxDepth(outboxStatusDeadLetter, a.state.DeadLetter)
		a.Metrics.SetBlindSpotSeconds(a.state.BlindSpotSeconds)
	}
	a.persistLocked()
}

func (a *app) persistLocked() {
	dir := filepath.Join(a.Config.Root, "var")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	snapshot := a.state
	redactStatus(&snapshot)
	b, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	tmp := filepath.Join(dir, "status.json.tmp")
	if os.WriteFile(tmp, b, 0o644) != nil {
		return
	}
	if err := os.Rename(tmp, filepath.Join(dir, "status.json")); err != nil {
		return
	}
}

func (a *app) snapshot() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.state
	if !s.LastListOK.IsZero() {
		gap := a.now().Sub(s.LastListOK).Seconds()
		if gap < 0 {
			gap = 0
		}
		s.BlindSpotSeconds = gap
	} else {
		s.BlindSpotSeconds = 0
	}
	redactStatus(&s)
	return s
}

// Runner is the long-running monitor hosted by tRPC-Go.
type Runner struct{ *app }

func Open(root string) (*Runner, error) {
	a, err := prepare(root)
	if err != nil {
		return nil, err
	}
	return &Runner{a}, nil
}

func (r *Runner) Close() error { return r.Store.Close() }

func (r *Runner) Loop(ctx context.Context) error { return r.app.Loop(ctx) }

func (r *Runner) Snapshot() Status { return r.snapshot() }

// SetMetrics attaches a Metrics recorder to the runner and its HTTP clients.
func (r *Runner) SetMetrics(m Metrics) { r.setMetrics(m) }

// ReplaceStatus overwrites the in-memory snapshot. Tests use it to drive HTTP probes.
func (r *Runner) ReplaceStatus(s Status) {
	r.mu.Lock()
	r.state = s
	r.mu.Unlock()
}

// MarkStopped clears the running flag in persisted status when the worker exits.
func (r *Runner) MarkStopped() {
	r.mu.Lock()
	r.state.Running = false
	r.state.PID = 0
	r.persistLocked()
	r.mu.Unlock()
}

func (s Status) Live(now time.Time) bool {
	return !s.UpdatedAt.IsZero() && now.Sub(s.UpdatedAt) < s.liveWindow()
}

// Ready reports that the process is running and the poll heartbeat is fresh.
func (s Status) Ready(now time.Time) bool {
	return s.Running && s.Live(now)
}

func (s Status) liveWindow() time.Duration {
	sec := s.Interval
	if s.WaitSeconds > sec {
		sec = s.WaitSeconds
	}
	window := time.Duration(sec)*time.Second*3 + 30*time.Second
	if window < time.Minute {
		window = time.Minute
	}
	return window
}

const transientEmptyFeedHealthWindow = 4 * time.Minute

func (s Status) isTransientEmptyFeed(now time.Time) bool {
	if s.EmptyListStreak <= 0 || s.LastListOK.IsZero() {
		return false
	}
	if !strings.Contains(s.LastError, "动态列表是空的") {
		return false
	}
	return now.Sub(s.LastListOK) < transientEmptyFeedHealthWindow
}

// Health fails when the last poll left a non-transient error, or the last successful list is too old.
func (s Status) Health(now time.Time) error {
	if !s.Live(now) {
		return fmt.Errorf("进程没有按时轮询")
	}
	if s.isTransientEmptyFeed(now) {
		return nil
	}
	if s.LastError != "" {
		return fmt.Errorf("%s", RedactSecrets(s.LastError))
	}
	if s.LastListOK.IsZero() || now.Sub(s.LastListOK) >= s.liveWindow() {
		return fmt.Errorf("最近一次成功拉取列表的时间过旧")
	}
	return nil
}
