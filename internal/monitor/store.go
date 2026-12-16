package monitor

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type row struct {
	post
	Hash         string
	NotifiedHash string
	DetailAt     time.Time
}

type store struct {
	db *sql.DB
}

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
		_ = db.Close()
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
);`)
	return err
}

type job struct {
	Fresh    bool
	Current  post
	Previous post
}

func (s *store) Enqueue(fresh bool, current, previous post) error {
	cur, err := json.Marshal(current)
	if err != nil {
		return err
	}
	prev, err := json.Marshal(previous)
	if err != nil {
		return err
	}
	freshBit := 0
	if fresh {
		freshBit = 1
	}
	_, err = s.db.Exec(`INSERT INTO outbox (opus_id, fresh, current, previous) VALUES (?, ?, ?, ?)
ON CONFLICT(opus_id) DO UPDATE SET fresh = excluded.fresh, current = excluded.current, previous = excluded.previous`,
		current.ID, freshBit, string(cur), string(prev))
	return err
}

func (s *store) Jobs() ([]job, error) {
	rows, err := s.db.Query(`SELECT fresh, current, previous FROM outbox ORDER BY opus_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []job
	for rows.Next() {
		var fresh int
		var cur, prev string
		if err := rows.Scan(&fresh, &cur, &prev); err != nil {
			return nil, err
		}
		var j job
		j.Fresh = fresh == 1
		if json.Unmarshal([]byte(cur), &j.Current) != nil || json.Unmarshal([]byte(prev), &j.Previous) != nil {
			return nil, fmt.Errorf("待发送记录损坏")
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *store) Ack(id, hash string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE dynamics SET notified_hash = ? WHERE opus_id = ?`, hash, id); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`DELETE FROM outbox WHERE opus_id = ?`, id); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func fingerprint(p post) string {
	images, _ := json.Marshal(p.Images)
	sum := sha256.Sum256([]byte(p.Text + "\n" + string(images) + "\n" + p.PubLabel))
	return hex.EncodeToString(sum[:])
}

func (s *store) Get(id string) (row, bool, error) {
	var r row
	var images string
	var detailAt int64
	err := s.db.QueryRow(`SELECT opus_id, pub_ts, pub_label, author, summary, text, images, hash, notified_hash, detail_at FROM dynamics WHERE opus_id = ?`, id).
		Scan(&r.ID, &r.PubTS, &r.PubLabel, &r.Author, &r.Summary, &r.Text, &images, &r.Hash, &r.NotifiedHash, &detailAt)
	if err == sql.ErrNoRows {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, err
	}
	if images != "" && json.Unmarshal([]byte(images), &r.Images) != nil {
		return row{}, false, fmt.Errorf("图片记录损坏")
	}
	r.DetailAt = time.Unix(detailAt, 0)
	return r, true, nil
}

func (s *store) Save(r row) error {
	images, err := json.Marshal(r.Images)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO dynamics (opus_id, pub_ts, pub_label, author, summary, text, images, hash, notified_hash, detail_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(opus_id) DO UPDATE SET
  pub_ts = excluded.pub_ts,
  pub_label = excluded.pub_label,
  author = excluded.author,
  summary = excluded.summary,
  text = excluded.text,
  images = excluded.images,
  hash = excluded.hash,
  notified_hash = excluded.notified_hash,
  detail_at = excluded.detail_at`,
		r.ID, r.PubTS, r.PubLabel, r.Author, r.Summary, r.Text, string(images), r.Hash, r.NotifiedHash, r.DetailAt.Unix())
	return err
}

func (s *store) Count() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM dynamics`).Scan(&n)
	return n, err
}

func (s *store) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT v FROM meta WHERE k = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func (s *store) SetMeta(key, val string) error {
	_, err := s.db.Exec(`INSERT INTO meta (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, key, val)
	return err
}
