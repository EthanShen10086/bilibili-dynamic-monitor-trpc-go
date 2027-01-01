package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	outboxStatusPending    = "pending"
	outboxStatusDelivering = "delivering"
	outboxStatusQueuedMQ   = "queued_mq"
	outboxStatusDelivered  = "delivered"
	outboxStatusDeadLetter = "dead_letter"

	defaultOutboxMaxAttempts  = 5
	defaultOutboxBaseBackoff  = 5 * time.Second
	defaultOutboxMaxBackoff   = 5 * time.Minute
	defaultOutboxSendTimeout  = 15 * time.Second
	defaultOutboxPollInterval = time.Second
	defaultOutboxStaleAfter   = 2 * time.Minute
	defaultPinTimeout         = 6 * time.Second
)

type outboxPayload struct {
	Current  post `json:"current"`
	Previous post `json:"previous"`
}

type outboxEvent struct {
	EventKey    string
	OpusID      string
	Kind        string
	Current     post
	Previous    post
	Status      string
	Attempts    int
	MaxAttempts int
	NextRetryAt time.Time
	LastError   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func outboxEventKey(kind string, current post) string {
	switch kind {
	case "new":
		return current.ID + ":new"
	case "pin":
		return current.ID + ":pin:" + current.PinRPID
	case "edit":
		return current.ID + ":edit:" + fingerprint(current)
	default:
		return current.ID + ":" + kind
	}
}

func (s *store) ensureOutboxEvents() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS outbox_events (
  event_key TEXT PRIMARY KEY,
  opus_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  attempts INTEGER NOT NULL DEFAULT 0,
  max_attempts INTEGER NOT NULL DEFAULT 5,
  next_retry_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_outbox_events_status_retry
  ON outbox_events(status, next_retry_at, created_at);`)
	if err != nil {
		return err
	}
	return s.migrateLegacyOutbox()
}

func (s *store) migrateLegacyOutbox() error {
	rows, err := s.db.Query(`SELECT opus_id, kind, current, previous FROM outbox`)
	if err != nil {
		return nil
	}
	type legacyRow struct {
		opusID, kind, cur, prev string
	}
	var legacy []legacyRow
	for rows.Next() {
		var r legacyRow
		if scanErr := rows.Scan(&r.opusID, &r.kind, &r.cur, &r.prev); scanErr != nil {
			logClose(rows.Close())
			return scanErr
		}
		legacy = append(legacy, r)
	}
	logClose(rows.Close())
	if len(legacy) == 0 {
		return nil
	}
	now := time.Now()
	for _, r := range legacy {
		var cur, prev post
		if json.Unmarshal([]byte(r.cur), &cur) != nil || json.Unmarshal([]byte(r.prev), &prev) != nil {
			continue
		}
		if err := s.EnqueueOutbox(r.kind, cur, prev, now, defaultOutboxMaxAttempts); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(`DELETE FROM outbox`)
	return err
}

func (s *store) EnqueueOutbox(kind string, current, previous post, now time.Time, maxAttempts int) error {
	return s.enqueueOutbox(kind, current, previous, now, maxAttempts, false)
}

func (s *store) enqueueOutbox(kind string, current, previous post, now time.Time, maxAttempts int, forceRequeue bool) error {
	if maxAttempts <= 0 {
		maxAttempts = defaultOutboxMaxAttempts
	}
	raw, err := json.Marshal(outboxPayload{Current: current, Previous: previous})
	if err != nil {
		return err
	}
	ts := now.Unix()
	key := outboxEventKey(kind, current)
	query := `
INSERT INTO outbox_events (
  event_key, opus_id, kind, payload_json, status, attempts, max_attempts, next_retry_at, last_error, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, 0, ?, ?, '', ?, ?)
ON CONFLICT(event_key) DO UPDATE SET
  payload_json = excluded.payload_json,
  updated_at = excluded.updated_at
WHERE outbox_events.status = 'pending'`
	if forceRequeue {
		query = `
INSERT INTO outbox_events (
  event_key, opus_id, kind, payload_json, status, attempts, max_attempts, next_retry_at, last_error, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, 0, ?, ?, '', ?, ?)
ON CONFLICT(event_key) DO UPDATE SET
  payload_json = excluded.payload_json,
  status = excluded.status,
  attempts = 0,
  next_retry_at = excluded.next_retry_at,
  last_error = '',
  updated_at = excluded.updated_at`
	}
	_, err = s.db.Exec(query, key, current.ID, kind, string(raw), outboxStatusPending, maxAttempts, ts, ts, ts)
	return err
}

// RecoverStaleOutbox resets delivering rows older than staleBefore back to pending.
func (s *store) RecoverStaleOutbox(staleBefore, now time.Time) (int64, error) {
	res, err := s.db.Exec(`
UPDATE outbox_events
SET status = ?, next_retry_at = ?, updated_at = ?
WHERE status = ? AND updated_at <= ?`,
		outboxStatusPending, now.Unix(), now.Unix(), outboxStatusDelivering, staleBefore.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ClaimNextOutbox atomically transitions the next ready pending row to delivering.
func (s *store) ClaimNextOutbox(now time.Time) (outboxEvent, bool, error) {
	return s.claimNextOutbox(now, false)
}

func (s *store) claimNextOutbox(now time.Time, ignoreRetryAfter bool) (outboxEvent, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return outboxEvent{}, false, err
	}
	var ev outboxEvent
	var payloadJSON string
	var nextRetry, createdAt, updatedAt int64
	cutoff := now.Unix()
	if ignoreRetryAfter {
		cutoff = 1<<62 - 1
	}
	err = tx.QueryRow(`
SELECT event_key, opus_id, kind, payload_json, status, attempts, max_attempts, next_retry_at, last_error, created_at, updated_at
FROM outbox_events
WHERE status = ? AND next_retry_at <= ?
ORDER BY CAST(opus_id AS INTEGER) ASC, opus_id ASC,
  CASE kind WHEN 'new' THEN 0 WHEN 'edit' THEN 1 WHEN 'pin' THEN 2 ELSE 3 END,
  next_retry_at ASC, created_at ASC
LIMIT 1`, outboxStatusPending, cutoff).Scan(
		&ev.EventKey, &ev.OpusID, &ev.Kind, &payloadJSON, &ev.Status,
		&ev.Attempts, &ev.MaxAttempts, &nextRetry, &ev.LastError, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		logClose(tx.Rollback())
		return outboxEvent{}, false, nil
	}
	if err != nil {
		logClose(tx.Rollback())
		return outboxEvent{}, false, err
	}
	if _, err := tx.Exec(`UPDATE outbox_events SET status = ?, updated_at = ? WHERE event_key = ?`,
		outboxStatusDelivering, now.Unix(), ev.EventKey); err != nil {
		logClose(tx.Rollback())
		return outboxEvent{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return outboxEvent{}, false, err
	}
	var p outboxPayload
	if err := json.Unmarshal([]byte(payloadJSON), &p); err != nil {
		return outboxEvent{}, false, fmt.Errorf("待发送记录损坏: %w", err)
	}
	ev.Current = p.Current
	ev.Previous = p.Previous
	ev.Status = outboxStatusDelivering
	ev.NextRetryAt = time.Unix(nextRetry, 0)
	ev.CreatedAt = time.Unix(createdAt, 0)
	ev.UpdatedAt = now
	return ev, true, nil
}

// IsOutboxDelivered reports whether eventKey has already been marked delivered in SQLite.
func (s *store) IsOutboxDelivered(eventKey string) (bool, error) {
	if s == nil || s.db == nil || strings.TrimSpace(eventKey) == "" {
		return false, nil
	}
	var status string
	err := s.db.QueryRow(`SELECT status FROM outbox_events WHERE event_key = ?`, eventKey).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status == outboxStatusDelivered, nil
}

func (s *store) MarkOutboxDelivered(ev outboxEvent, hash, pin string, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if ev.Kind == "pin" {
		_, err = tx.Exec(`UPDATE dynamics SET pin_notified = ?, delivered = 1 WHERE opus_id = ?`, pin, ev.OpusID)
	} else {
		_, err = tx.Exec(`UPDATE dynamics SET notified_hash = ?, delivered = 1 WHERE opus_id = ?`, hash, ev.OpusID)
	}
	if err != nil {
		logClose(tx.Rollback())
		return err
	}
	if _, err := tx.Exec(`UPDATE outbox_events SET status = ?, last_error = '', updated_at = ? WHERE event_key = ?`,
		outboxStatusDelivered, now.Unix(), ev.EventKey); err != nil {
		logClose(tx.Rollback())
		return err
	}
	return tx.Commit()
}

func outboxRetryDelay(attempts int, base, maxDelay time.Duration) time.Duration {
	if base <= 0 {
		base = defaultOutboxBaseBackoff
	}
	if maxDelay < base {
		maxDelay = base
	}
	if attempts <= 1 {
		return base
	}
	shift := attempts - 1
	if shift > 10 {
		shift = 10
	}
	d := base << shift
	if d > maxDelay || d <= 0 {
		return maxDelay
	}
	return d
}

func (s *store) MarkOutboxRetryOrDead(eventKey, errMsg string, now time.Time, baseBackoff, maxBackoff time.Duration) (dead bool, attempts int, nextRetry time.Time, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, 0, time.Time{}, err
	}
	var curAttempts, maxAttempts int
	if err := tx.QueryRow(`SELECT attempts, max_attempts FROM outbox_events WHERE event_key = ?`, eventKey).
		Scan(&curAttempts, &maxAttempts); err != nil {
		logClose(tx.Rollback())
		return false, 0, time.Time{}, err
	}
	attempts = curAttempts + 1
	if maxAttempts <= 0 {
		maxAttempts = defaultOutboxMaxAttempts
	}
	cleanErr := safeLogString(errMsg)
	if attempts >= maxAttempts {
		_, err = tx.Exec(`
UPDATE outbox_events
SET status = ?, attempts = ?, last_error = ?, updated_at = ?
WHERE event_key = ?`, outboxStatusDeadLetter, attempts, cleanErr, now.Unix(), eventKey)
		if err != nil {
			logClose(tx.Rollback())
			return false, attempts, time.Time{}, err
		}
		return true, attempts, time.Time{}, tx.Commit()
	}
	delay := outboxRetryDelay(attempts, baseBackoff, maxBackoff)
	nextRetry = now.Add(delay)
	_, err = tx.Exec(`
UPDATE outbox_events
SET status = ?, attempts = ?, next_retry_at = ?, last_error = ?, updated_at = ?
WHERE event_key = ?`, outboxStatusPending, attempts, nextRetry.Unix(), cleanErr, now.Unix(), eventKey)
	if err != nil {
		logClose(tx.Rollback())
		return false, attempts, time.Time{}, err
	}
	return false, attempts, nextRetry, tx.Commit()
}

func (s *store) MarkOutboxQueuedMQ(eventKey string, now time.Time) error {
	_, err := s.db.Exec(
		`UPDATE outbox_events SET status = ?, last_error = '', updated_at = ? WHERE event_key = ? AND status = ?`,
		outboxStatusQueuedMQ, now.Unix(), eventKey, outboxStatusDelivering,
	)
	return err
}

func (s *store) RequeueOutboxPending(eventKey, errMsg string, now time.Time, delay time.Duration) error {
	if delay <= 0 {
		delay = time.Second
	}
	nextRetry := now.Add(delay).Unix()
	_, err := s.db.Exec(
		`UPDATE outbox_events SET status = ?, next_retry_at = ?, last_error = ?, updated_at = ? WHERE event_key = ? AND status = ?`,
		outboxStatusPending, nextRetry, safeLogString(errMsg), now.Unix(), eventKey, outboxStatusDelivering,
	)
	return err
}

func (s *store) MarkOutboxDeadLetter(eventKey string, attempts int, errMsg string, now time.Time) error {
	_, err := s.db.Exec(
		`UPDATE outbox_events SET status = ?, attempts = ?, last_error = ?, updated_at = ? WHERE event_key = ?`,
		outboxStatusDeadLetter, attempts, safeLogString(errMsg), now.Unix(), eventKey,
	)
	return err
}

func (s *store) OutboxCounts() (pending, delivering, deadLetter int, err error) {
	rows, err := s.db.Query(`SELECT status, COUNT(1) FROM outbox_events WHERE status IN ('pending', 'delivering', 'queued_mq', 'dead_letter') GROUP BY status`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { logClose(rows.Close()) }()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return 0, 0, 0, err
		}
		switch st {
		case outboxStatusPending:
			pending = n
		case outboxStatusDelivering, outboxStatusQueuedMQ:
			delivering += n
		case outboxStatusDeadLetter:
			deadLetter = n
		}
	}
	return pending, delivering, deadLetter, rows.Err()
}

func (s *store) OutboxByStatus(status string) ([]outboxEvent, error) {
	rows, err := s.db.Query(`
SELECT event_key, opus_id, kind, payload_json, status, attempts, max_attempts, next_retry_at, last_error, created_at, updated_at
FROM outbox_events
WHERE status = ?
ORDER BY CAST(opus_id AS INTEGER) ASC, opus_id ASC,
  CASE kind WHEN 'new' THEN 0 WHEN 'edit' THEN 1 WHEN 'pin' THEN 2 ELSE 3 END,
  created_at ASC`, status)
	if err != nil {
		return nil, err
	}
	defer func() { logClose(rows.Close()) }()
	var out []outboxEvent
	for rows.Next() {
		var ev outboxEvent
		var payloadJSON string
		var nextRetry, createdAt, updatedAt int64
		if err := rows.Scan(
			&ev.EventKey, &ev.OpusID, &ev.Kind, &payloadJSON, &ev.Status,
			&ev.Attempts, &ev.MaxAttempts, &nextRetry, &ev.LastError, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		var p outboxPayload
		if err := json.Unmarshal([]byte(payloadJSON), &p); err != nil {
			return nil, err
		}
		ev.Current = p.Current
		ev.Previous = p.Previous
		ev.NextRetryAt = time.Unix(nextRetry, 0)
		ev.CreatedAt = time.Unix(createdAt, 0)
		ev.UpdatedAt = time.Unix(updatedAt, 0)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (a *app) outboxMaxAttempts() int {
	if a.OutboxMaxAttempts > 0 {
		return a.OutboxMaxAttempts
	}
	return defaultOutboxMaxAttempts
}

func (a *app) outboxBaseBackoff() time.Duration {
	if a.OutboxBaseBackoff > 0 {
		return a.OutboxBaseBackoff
	}
	return defaultOutboxBaseBackoff
}

func (a *app) outboxMaxBackoff() time.Duration {
	if a.OutboxMaxBackoff > 0 {
		return a.OutboxMaxBackoff
	}
	return defaultOutboxMaxBackoff
}

func (a *app) outboxSendTimeout() time.Duration {
	if a.OutboxSendTimeout > 0 {
		return a.OutboxSendTimeout
	}
	return defaultOutboxSendTimeout
}

func (a *app) outboxPollInterval() time.Duration {
	if a.OutboxPollInterval > 0 {
		return a.OutboxPollInterval
	}
	return defaultOutboxPollInterval
}

func (a *app) pinTimeout() time.Duration {
	if a.PinTimeout > 0 {
		return a.PinTimeout
	}
	return defaultPinTimeout
}

func (a *app) signalOutbox() {
	a.outboxMu.Lock()
	ch := a.outboxWake
	a.outboxMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (a *app) recoverOutboxOnStart() {
	if a.Store == nil {
		return
	}
	now := a.now()
	recovered, err := a.Store.RecoverStaleOutbox(now.Add(time.Hour), now)
	if err != nil {
		Event(a.Config.Root, "outbox_recover_failed", map[string]any{"reason": safeLogReason(err)})
		return
	}
	if recovered > 0 {
		Event(a.Config.Root, "outbox_recovered", map[string]any{"count": recovered})
	}
	a.refreshOutboxMetrics()
}

func (a *app) refreshOutboxMetrics() {
	if a.Store == nil {
		return
	}
	pending, delivering, deadLetter, err := a.Store.OutboxCounts()
	if err != nil {
		return
	}
	totalPending := pending + delivering
	a.mu.Lock()
	a.state.Pending = totalPending
	a.state.DeadLetter = deadLetter
	a.mu.Unlock()
	if a.Metrics != nil {
		a.Metrics.SetOutboxDepth(outboxStatusPending, totalPending)
		a.Metrics.SetOutboxDepth(outboxStatusDeadLetter, deadLetter)
	}
}

func (a *app) runOutboxWorker(ctx context.Context) {
	defer RecoverAndLog("outbox_worker")
	a.outboxMu.Lock()
	if a.outboxWake == nil {
		a.outboxWake = make(chan struct{}, 1)
	}
	wake := a.outboxWake
	a.outboxMu.Unlock()

	ticker := time.NewTicker(a.outboxPollInterval())
	defer ticker.Stop()

	for {
		a.drainReadyOutbox(ctx)
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
			if a.Store != nil {
				if _, err := a.Store.RecoverStaleOutbox(a.now().Add(-defaultOutboxStaleAfter), a.now()); err != nil {
					Event(a.Config.Root, "outbox_recover_failed", map[string]any{"reason": safeLogReason(err)})
				}
			}
		}
	}
}

func (a *app) drainReadyOutbox(ctx context.Context) {
	for ctx.Err() == nil {
		progressed, err := a.deliverNextOutbox(ctx)
		if err != nil || !progressed {
			break
		}
	}
	a.refreshOutboxMetrics()
}

// drainOutboxOnce delivers all currently ready outbox items synchronously (used when
// Poll is called directly without the background Loop worker).
func (a *app) drainOutboxOnce(ctx context.Context) error {
	pending, delivering, _, err := a.Store.OutboxCounts()
	if err != nil {
		return err
	}
	if pending+delivering == 0 {
		a.refreshOutboxMetrics()
		return nil
	}
	if strings.TrimSpace(a.Config.Webhook) == "" {
		return fmt.Errorf("有 %d 条动态待发送，还没有配置飞书 Webhook", pending+delivering)
	}
	for ctx.Err() == nil {
		progressed, sendErr := a.deliverNextOutboxWithMode(ctx, true)
		if sendErr != nil {
			a.refreshOutboxMetrics()
			return sendErr
		}
		if !progressed {
			break
		}
	}
	a.refreshOutboxMetrics()
	return nil
}

func (a *app) deliverNextOutbox(ctx context.Context) (bool, error) {
	return a.deliverNextOutboxWithMode(ctx, false)
}

func (a *app) deliverNextOutboxWithMode(ctx context.Context, ignoreRetryAfter bool) (bool, error) {
	if a.Store == nil {
		return false, nil
	}
	if strings.TrimSpace(a.Config.Webhook) == "" {
		return false, nil
	}
	ev, ok, err := a.Store.claimNextOutbox(a.now(), ignoreRetryAfter)
	if err != nil || !ok {
		return false, err
	}
	if a.mqBridge != nil {
		return true, a.publishOutboxToMQ(ctx, ev)
	}
	return true, a.deliverOutboxEvent(ctx, ev)
}

func (a *app) sendOutboxCard(ctx context.Context, ev outboxEvent) error {
	var note card
	if ev.Kind == "pin" {
		note = buildPinCard(a.Config.Name(ev.Current.Author), ev.Current)
	} else {
		note = buildCard(a.Config.Name(ev.Current.Author), ev.Kind == "new", ev.Current, ev.Previous)
	}
	sendCtx, cancel := context.WithTimeout(ctx, a.outboxSendTimeout())
	defer cancel()
	return a.Send.Send(sendCtx, note)
}

func (a *app) completeOutboxDelivery(ev outboxEvent) error {
	Event(a.Config.Root, "send_ok", map[string]any{"opus_id": ev.Current.ID, "kind": ev.Kind})
	if a.Metrics != nil {
		a.Metrics.IncDelivery(ev.Kind, "delivered")
		if !ev.CreatedAt.IsZero() {
			dur := a.now().Sub(ev.CreatedAt)
			if dur < 0 {
				dur = 0
			}
			a.Metrics.ObserveOutboxDeliveryDuration(ev.Kind, dur)
		}
		if ev.Current.PubTS > 0 {
			lag := a.now().Sub(time.Unix(ev.Current.PubTS, 0))
			if lag < 0 {
				lag = 0
			}
			a.Metrics.ObservePublishToPush(normalizePostKind(ev.Current), ev.Kind, lag)
		}
	}
	if err := a.Store.MarkOutboxDelivered(ev, fingerprint(ev.Current), ev.Current.PinRPID, a.now()); err != nil {
		return err
	}
	a.refreshOutboxMetrics()
	return nil
}

func (a *app) deliverOutboxEvent(ctx context.Context, ev outboxEvent) error {
	if err := a.sendOutboxCard(ctx, ev); err != nil {
		a.recordOutboxFailure(ev, err)
		return err
	}
	return a.completeOutboxDelivery(ev)
}

func (a *app) recordOutboxFailure(ev outboxEvent, sendErr error) {
	dead, attempts, nextRetry, markErr := a.Store.MarkOutboxRetryOrDead(
		ev.EventKey, sendErr.Error(), a.now(), a.outboxBaseBackoff(), a.outboxMaxBackoff(),
	)
	if a.Metrics != nil {
		a.Metrics.IncDelivery(ev.Kind, "failed")
		if dead {
			a.Metrics.IncDelivery(ev.Kind, "dead_letter")
		} else {
			a.Metrics.IncDelivery(ev.Kind, "retry")
		}
	}
	details := map[string]any{
		"opus_id":  ev.Current.ID,
		"kind":     ev.Kind,
		"attempts": attempts,
		"dead":     dead,
		"reason":   safeLogReason(sendErr),
	}
	if !dead && !nextRetry.IsZero() {
		details["next_retry_at"] = nextRetry.UTC().Format(time.RFC3339)
	}
	if markErr != nil {
		details["mark_error"] = safeLogReason(markErr)
	}
	if dead {
		Event(a.Config.Root, "send_dead_letter", details)
	} else {
		Event(a.Config.Root, "send_failed", details)
	}
	a.refreshOutboxMetrics()
}
