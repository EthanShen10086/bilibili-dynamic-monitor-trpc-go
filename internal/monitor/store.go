package monitor

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var relativePubLabel = regexp.MustCompile(`^(刚刚|昨天|前天|d+s*(秒|分钟|小时|天)前)$`)

type row struct {
	post
	Hash         string
	NotifiedHash string
	PinNotified  string
	Delivered    bool
	DetailAt     time.Time
	PinChecked   time.Time
}

type store struct {
	db *sql.DB
}

type rowScanner interface {
	Scan(dest ...any) error
}

const dynamicsRowColumns = "opus_id, pub_ts, pub_label, author, summary, text, images, hash, notified_hash, detail_at, comment_type, comment_id, pin_rpid, pin_user, pin_text, pin_likes, pin_replies, pin_at, pin_notified, pin_checked, delivered, video, duration, jump, bvid, charging, charging_hint, kind, additional, orig"

const dynamicsPostColumns = "d.opus_id, d.pub_ts, d.pub_label, d.author, d.summary, d.text, d.images, d.comment_type, d.comment_id, d.video, d.duration, d.jump, d.bvid, d.charging, d.charging_hint, d.kind, d.additional, d.orig"

func openStore(path string) (*store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &store{db: db}
	if err := s.migrate(); err != nil {
		logClose(db.Close())
		return nil, err
	}
	return s, nil
}

func (s *store) Close() error { return s.db.Close() }

func (s *store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS dynamics (
  opus_id TEXT PRIMARY KEY,
  pub_ts INTEGER NOT NULL,
  pub_label TEXT NOT NULL,
  author TEXT NOT NULL,
  summary TEXT NOT NULL,
  text TEXT NOT NULL,
  images TEXT NOT NULL,
  hash TEXT NOT NULL,
  notified_hash TEXT NOT NULL,
  detail_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS outbox (
  opus_id TEXT PRIMARY KEY,
  fresh INTEGER NOT NULL,
  current TEXT NOT NULL,
  previous TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS meta (
  k TEXT PRIMARY KEY,
  v TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS image_cache (
  url TEXT PRIMARY KEY,
  image_key TEXT NOT NULL,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);`)
	if err != nil {
		return err
	}
	for _, col := range []struct{ name, def string }{
		{"comment_type", "INTEGER NOT NULL DEFAULT 0"},
		{"comment_id", "TEXT NOT NULL DEFAULT ''"},
		{"pin_rpid", "TEXT NOT NULL DEFAULT ''"},
		{"pin_user", "TEXT NOT NULL DEFAULT ''"},
		{"pin_text", "TEXT NOT NULL DEFAULT ''"},
		{"pin_likes", "INTEGER NOT NULL DEFAULT 0"},
		{"pin_replies", "INTEGER NOT NULL DEFAULT 0"},
		{"pin_at", "INTEGER NOT NULL DEFAULT 0"},
		{"pin_notified", "TEXT NOT NULL DEFAULT ''"},
		{"pin_checked", "INTEGER NOT NULL DEFAULT 0"},
		{"delivered", "INTEGER NOT NULL DEFAULT 0"},
		{"video", "INTEGER NOT NULL DEFAULT 0"},
		{"duration", "INTEGER NOT NULL DEFAULT 0"},
		{"jump", "TEXT NOT NULL DEFAULT ''"},
		{"bvid", "TEXT NOT NULL DEFAULT ''"},
		{"charging", "INTEGER NOT NULL DEFAULT 0"},
		{"charging_hint", "TEXT NOT NULL DEFAULT ''"},
		{"kind", "TEXT NOT NULL DEFAULT ''"},
		{"additional", "TEXT NOT NULL DEFAULT ''"},
		{"orig", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("dynamics", col.name, col.def); err != nil {
			return err
		}
	}
	return s.ensureOutboxKind()
}

func (s *store) ensureColumn(table, name, def string) error {
	rows, err := s.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer func() { logClose(rows.Close()) }()
	for rows.Next() {
		var cid int
		var col, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &col, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if col == name {
			return nil
		}
	}
	_, err = s.db.Exec("ALTER TABLE " + table + " ADD COLUMN " + name + " " + def)
	return err
}

func (s *store) ensureOutboxKind() error {
	rows, err := s.db.Query("PRAGMA table_info(outbox)")
	if err != nil {
		return err
	}
	hasKind := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			logClose(rows.Close())
			return err
		}
		if name == "kind" {
			hasKind = true
		}
	}
	logClose(rows.Close())
	if hasKind {
		return nil
	}
	if _, err = s.db.Exec(`ALTER TABLE outbox RENAME TO outbox_old`); err != nil {
		return err
	}
	if _, err = s.db.Exec(`CREATE TABLE outbox (
  opus_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  current TEXT NOT NULL,
  previous TEXT NOT NULL,
  PRIMARY KEY (opus_id, kind)
)`); err != nil {
		return err
	}
	if _, err = s.db.Exec(`INSERT INTO outbox (opus_id, kind, current, previous)
SELECT opus_id, CASE fresh WHEN 1 THEN 'new' ELSE 'edit' END, current, previous FROM outbox_old`); err != nil {
		return err
	}
	_, err = s.db.Exec(`DROP TABLE outbox_old`)
	return err
}

type job struct {
	Kind     string
	Current  post
	Previous post
}

func (s *store) Enqueue(kind string, current, previous post) error {
	cur, err := json.Marshal(current)
	if err != nil {
		return err
	}
	prev, err := json.Marshal(previous)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO outbox (opus_id, kind, current, previous) VALUES (?, ?, ?, ?)
ON CONFLICT(opus_id, kind) DO UPDATE SET current = excluded.current, previous = excluded.previous`,
		current.ID, kind, string(cur), string(prev))
	return err
}

func (s *store) Pending() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM outbox`).Scan(&n)
	return n, err
}

func (s *store) Jobs() ([]job, error) {
	rows, err := s.db.Query(`SELECT kind, current, previous FROM outbox
ORDER BY CAST(opus_id AS INTEGER), opus_id,
  CASE kind WHEN 'new' THEN 0 WHEN 'edit' THEN 1 WHEN 'pin' THEN 2 ELSE 3 END`)
	if err != nil {
		return nil, err
	}
	defer func() { logClose(rows.Close()) }()
	var jobs []job
	for rows.Next() {
		var cur, prev string
		var j job
		if err := rows.Scan(&j.Kind, &cur, &prev); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(cur), &j.Current) != nil || json.Unmarshal([]byte(prev), &j.Previous) != nil {
			return nil, fmt.Errorf("待发送记录损坏")
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *store) Ack(id, kind, hash, pin string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if kind == "pin" {
		_, err = tx.Exec(`UPDATE dynamics SET pin_notified = ?, delivered = 1 WHERE opus_id = ?`, pin, id)
	} else {
		_, err = tx.Exec(`UPDATE dynamics SET notified_hash = ?, delivered = 1 WHERE opus_id = ?`, hash, id)
	}
	if err != nil {
		logClose(tx.Rollback())
		return err
	}
	if _, err := tx.Exec(`DELETE FROM outbox WHERE opus_id = ? AND kind = ?`, id, kind); err != nil {
		logClose(tx.Rollback())
		return err
	}
	return tx.Commit()
}

func isRelativePubLabel(label string) bool {
	label = strings.TrimSpace(label)
	return label != "" && relativePubLabel.MatchString(label)
}

func fingerprintTimePart(p post) string {
	if p.PubTS > 0 {
		return strconv.FormatInt(p.PubTS, 10)
	}
	label := strings.TrimSpace(p.PubLabel)
	if label == "" || isRelativePubLabel(label) {
		return ""
	}
	return label
}

// fingerprint hashes stable content: body text, images, and absolute publish time (not relative PubLabel).
func fingerprint(p post) string {
	imgs := p.Images
	if imgs == nil {
		imgs = []string{}
	}
	images, err := json.Marshal(imgs)
	if err != nil {
		images = []byte("[]")
	}
	sum := sha256.Sum256([]byte(p.Text + "\n" + string(images) + "\n" + fingerprintTimePart(p)))
	return hex.EncodeToString(sum[:])
}

func contentChanged(current, previous post) bool {
	return fingerprint(current) != fingerprint(previous)
}

// listSummaryUnchanged is true when the dynamic was already notified and the feed summary line is stable.
func listSummaryUnchanged(ok bool, known row, item post) bool {
	return ok && known.NotifiedHash != "" && item.Summary != "" && item.Summary == known.Summary
}

func scanRow(sc rowScanner) (row, error) {
	var r row
	var images string
	var detailAt, pinChecked int64
	var delivered, video, charging int
	err := sc.Scan(
		&r.ID, &r.PubTS, &r.PubLabel, &r.Author, &r.Summary, &r.Text, &images,
		&r.Hash, &r.NotifiedHash, &detailAt, &r.CommentType, &r.CommentID,
		&r.PinRPID, &r.PinUser, &r.PinText, &r.PinLikes, &r.PinReplies, &r.PinAt,
		&r.PinNotified, &pinChecked, &delivered, &video, &r.Duration, &r.Jump,
		&r.Bvid, &charging, &r.ChargingHint, &r.Kind, &r.Additional, &r.Orig,
	)
	if err != nil {
		return row{}, err
	}
	if images != "" && json.Unmarshal([]byte(images), &r.Images) != nil {
		return row{}, fmt.Errorf("图片记录损坏")
	}
	r.DetailAt = time.Unix(detailAt, 0)
	r.PinChecked = time.Unix(pinChecked, 0)
	r.Delivered = delivered == 1
	r.Video = video == 1
	r.Charging = charging == 1
	return r, nil
}

func scanPost(sc rowScanner) (post, error) {
	var p post
	var images string
	var video, charging int
	err := sc.Scan(
		&p.ID, &p.PubTS, &p.PubLabel, &p.Author, &p.Summary, &p.Text, &images,
		&p.CommentType, &p.CommentID, &video, &p.Duration, &p.Jump, &p.Bvid,
		&charging, &p.ChargingHint, &p.Kind, &p.Additional, &p.Orig,
	)
	if err != nil {
		return post{}, err
	}
	p.Video = video == 1
	p.Charging = charging == 1
	if images != "" && json.Unmarshal([]byte(images), &p.Images) != nil {
		return post{}, fmt.Errorf("图片记录损坏")
	}
	return p, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *store) Get(id string) (row, bool, error) {
	r, err := scanRow(s.db.QueryRow("SELECT "+dynamicsRowColumns+" FROM dynamics WHERE opus_id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, err
	}
	return r, true, nil
}

func (s *store) Save(r row) error {
	images, err := json.Marshal(r.Images)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO dynamics (`+dynamicsRowColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(opus_id) DO UPDATE SET
  pub_ts = excluded.pub_ts,
  pub_label = excluded.pub_label,
  author = excluded.author,
  summary = excluded.summary,
  text = excluded.text,
  images = excluded.images,
  hash = excluded.hash,
  notified_hash = excluded.notified_hash,
  detail_at = excluded.detail_at,
  comment_type = excluded.comment_type,
  comment_id = excluded.comment_id,
  pin_rpid = excluded.pin_rpid,
  pin_user = excluded.pin_user,
  pin_text = excluded.pin_text,
  pin_likes = excluded.pin_likes,
  pin_replies = excluded.pin_replies,
  pin_at = excluded.pin_at,
  pin_notified = excluded.pin_notified,
  pin_checked = excluded.pin_checked,
  delivered = excluded.delivered,
  video = excluded.video,
  duration = excluded.duration,
  jump = excluded.jump,
  bvid = excluded.bvid,
  charging = excluded.charging,
  charging_hint = excluded.charging_hint,
  kind = excluded.kind,
  additional = excluded.additional,
  orig = excluded.orig`,
		r.ID, r.PubTS, r.PubLabel, r.Author, r.Summary, r.Text, string(images), r.Hash, r.NotifiedHash, r.DetailAt.Unix(), r.CommentType, r.CommentID, r.PinRPID, r.PinUser, r.PinText, r.PinLikes, r.PinReplies, r.PinAt, r.PinNotified, r.PinChecked.Unix(), boolToInt(r.Delivered), boolToInt(r.Video), r.Duration, r.Jump, r.Bvid, boolToInt(r.Charging), r.ChargingHint, r.Kind, r.Additional, r.Orig)
	return err
}

func (s *store) KeepOld(cutoff int64) error {
	_, err := s.db.Exec(`UPDATE dynamics SET delivered = 1 WHERE delivered = 0 AND (pub_ts = 0 OR pub_ts < ?)`, cutoff)
	return err
}

func (s *store) UnsentSince(cutoff int64) ([]post, error) {
	rows, err := s.db.Query(`SELECT `+dynamicsPostColumns+`
FROM dynamics d
WHERE d.delivered = 0 AND d.pub_ts >= ?
  AND NOT EXISTS (SELECT 1 FROM outbox o WHERE o.opus_id = d.opus_id AND o.kind = 'new')
ORDER BY d.pub_ts, CAST(d.opus_id AS INTEGER), d.opus_id`, cutoff)
	if err != nil {
		return nil, err
	}
	defer func() { logClose(rows.Close()) }()
	var posts []post
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, err
		}
		posts = append(posts, p)
	}
	return posts, rows.Err()
}

func (s *store) Count() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM dynamics`).Scan(&n)
	return n, err
}

func (s *store) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT v FROM meta WHERE k = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *store) SetMeta(key, val string) error {
	_, err := s.db.Exec(`INSERT INTO meta (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, key, val)
	return err
}

func (s *store) GetImage(url string) (cardImage, bool) {
	if s == nil || s.db == nil || url == "" {
		return cardImage{}, false
	}
	var im cardImage
	err := s.db.QueryRow(`SELECT image_key, width, height FROM image_cache WHERE url = ?`, url).Scan(&im.Key, &im.Width, &im.Height)
	if err != nil || im.Key == "" {
		return cardImage{}, false
	}
	return im, true
}

func (s *store) PutImage(url string, im cardImage) error {
	if s == nil || s.db == nil || url == "" || im.Key == "" {
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO image_cache (url, image_key, width, height, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(url) DO UPDATE SET
  image_key = excluded.image_key,
  width = excluded.width,
  height = excluded.height,
  updated_at = excluded.updated_at`,
		url, im.Key, im.Width, im.Height, time.Now().Unix())
	return err
}
