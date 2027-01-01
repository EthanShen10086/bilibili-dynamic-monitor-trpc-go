package monitor

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	defaultDLQListLimit = 50
	maxDLQListLimit     = 500
)

// DLQItem represents a dead-lettered outbox event with secrets redacted.
type DLQItem struct {
	EventKey    string    `json:"event_key"`
	OpusID      string    `json:"opus_id"`
	Kind        string    `json:"kind"`
	Attempts    int       `json:"attempts"`
	MaxAttempts int       `json:"max_attempts"`
	LastError   string    `json:"last_error"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func normalizeDLQLimit(limit int) int {
	if limit <= 0 {
		return defaultDLQListLimit
	}
	if limit > maxDLQListLimit {
		return maxDLQListLimit
	}
	return limit
}

// ListDeadLetters returns dead-letter outbox rows ordered by updated_at desc.
func (s *store) ListDeadLetters(limit int) ([]DLQItem, error) {
	limit = normalizeDLQLimit(limit)
	rows, err := s.db.Query(`
SELECT event_key, opus_id, kind, attempts, max_attempts, last_error, created_at, updated_at
FROM outbox_events
WHERE status = ?
ORDER BY updated_at DESC, created_at DESC
LIMIT ?`, outboxStatusDeadLetter, limit)
	if err != nil {
		return nil, err
	}
	defer func() { logClose(rows.Close()) }()
	items := make([]DLQItem, 0)
	for rows.Next() {
		var it DLQItem
		var createdTS, updatedTS int64
		if err := rows.Scan(
			&it.EventKey, &it.OpusID, &it.Kind,
			&it.Attempts, &it.MaxAttempts, &it.LastError,
			&createdTS, &updatedTS,
		); err != nil {
			return nil, err
		}
		it.LastError = RedactSecrets(it.LastError)
		it.CreatedAt = time.Unix(createdTS, 0).UTC()
		it.UpdatedAt = time.Unix(updatedTS, 0).UTC()
		items = append(items, it)
	}
	return items, rows.Err()
}

// ReplayDeadLetters resets matching dead-letter rows back to pending so the worker re-delivers them.
func (s *store) ReplayDeadLetters(eventKey string, all bool, now time.Time) (int64, error) {
	eventKey = strings.TrimSpace(eventKey)
	if !all && eventKey == "" {
		return 0, fmt.Errorf("必须指定 --key <event_key> 或 --all")
	}
	if all && eventKey != "" {
		return 0, fmt.Errorf("--key 与 --all 不能同时指定")
	}
	ts := now.Unix()
	var (
		res interface{ RowsAffected() (int64, error) }
		err error
	)
	if all {
		res, err = s.db.Exec(`
UPDATE outbox_events
SET status = ?, attempts = 0, next_retry_at = ?, last_error = '', updated_at = ?
WHERE status = ?`, outboxStatusPending, ts, ts, outboxStatusDeadLetter)
	} else {
		res, err = s.db.Exec(`
UPDATE outbox_events
SET status = ?, attempts = 0, next_retry_at = ?, last_error = '', updated_at = ?
WHERE status = ? AND event_key = ?`, outboxStatusPending, ts, ts, outboxStatusDeadLetter, eventKey)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListDLQ lists dead-letter outbox rows from the runner's SQLite store.
func (r *Runner) ListDLQ(limit int) ([]DLQItem, error) {
	if r == nil || r.Store == nil {
		return nil, fmt.Errorf("store 未初始化")
	}
	return r.Store.ListDeadLetters(limit)
}

// ReplayDLQ requeues dead-letter rows and immediately wakes up the outbox/MQ worker.
func (r *Runner) ReplayDLQ(eventKey string, all bool) (int64, error) {
	if r == nil || r.Store == nil {
		return 0, fmt.Errorf("store 未初始化")
	}
	n, err := r.Store.ReplayDeadLetters(eventKey, all, r.now())
	if err != nil {
		return 0, err
	}
	if n > 0 {
		r.refreshOutboxMetrics()
		r.signalOutbox()
	}
	return n, nil
}

// RunDLQ executes the "dlq list" or "dlq replay" CLI subcommand.
func RunDLQ(root string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: dlq list [--limit N] | dlq replay [--key <event_key> | --all]")
	}
	cfg, err := LoadConfig(root)
	if err != nil {
		return err
	}
	st, err := openStore(cfg.SQLitePath)
	if err != nil {
		return err
	}
	defer func() { logClose(st.Close()) }()
	switch args[0] {
	case "list":
		limit, err := parseDLQListArgs(args[1:])
		if err != nil {
			return err
		}
		return runDLQList(st, limit, out)
	case "replay":
		key, all, err := parseDLQReplayArgs(args[1:])
		if err != nil {
			return err
		}
		return runDLQReplay(st, key, all, out)
	default:
		return fmt.Errorf("未知 dlq 子命令 %q，支持 list / replay", args[0])
	}
}

func parseDLQListArgs(args []string) (int, error) {
	limit := defaultDLQListLimit
	for i := 0; i < len(args); i++ {
		if args[i] == "--limit" {
			if i+1 >= len(args) {
				return 0, fmt.Errorf("--limit 需要正整数")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return 0, fmt.Errorf("--limit 需要正整数")
			}
			limit = n
			continue
		}
		return 0, fmt.Errorf("未知参数 %s", args[i])
	}
	return normalizeDLQLimit(limit), nil
}

func parseDLQReplayArgs(args []string) (string, bool, error) {
	var key string
	var all bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--all":
			all = true
		case "--key":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("--key 需要 event_key")
			}
			i++
			key = strings.TrimSpace(args[i])
		default:
			return "", false, fmt.Errorf("未知参数 %s", args[i])
		}
	}
	if !all && key == "" {
		return "", false, fmt.Errorf("请指定 --key <event_key> 或 --all")
	}
	if all && key != "" {
		return "", false, fmt.Errorf("--key 与 --all 不能同时指定")
	}
	return key, all, nil
}

func runDLQList(st *store, limit int, out io.Writer) error {
	items, err := st.ListDeadLetters(limit)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		_, err = fmt.Fprintln(out, "dead_letter 为空（0 条）")
		return err
	}
	for _, it := range items {
		if _, err := fmt.Fprintf(
			out,
			"%s\topus_id=%s\tkind=%s\tattempts=%d/%d\tupdated_at=%s\tlast_error=%s\n",
			it.EventKey, it.OpusID, it.Kind, it.Attempts, it.MaxAttempts,
			it.UpdatedAt.Format(time.RFC3339), it.LastError,
		); err != nil {
			return err
		}
	}
	return nil
}

func runDLQReplay(st *store, key string, all bool, out io.Writer) error {
	n, err := st.ReplayDeadLetters(key, all, time.Now())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "已重新入队 %d 条死信记录\n", n)
	return err
}
