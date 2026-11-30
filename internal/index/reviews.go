package index

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"

	"pdf-watcher/internal/meta"
)

// Store the recognized proposal separately from the completed import index.
type Review struct {
	ID, Revision, ServerID, FileHash           string
	Path, WatchDir, CollectionID, LookupFamily string
	Destination                                *CollectionDestination `json:",omitempty"`
	Record                                     meta.Record
	TargetKey                                  string
	Target                                     meta.Record
	ParentKey, AttachmentKey                   string // reserved keys for retry after interruption
	Supplement, Started                        bool
}

// Key identifies an existing Zotero collection. Leaf is used for an automatic
// collection that can be created under pdf-watcher after approval.
type CollectionDestination struct {
	Key, Leaf, Path string
}

func (s *Store) AddReview(r *Review) (bool, error) {
	r.ID, r.Revision = rand.Text(), rand.Text()
	data, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec("INSERT INTO pending_reviews(id,server_id,file_hash,payload) VALUES(?,?,?,?) ON CONFLICT(server_id,file_hash) DO NOTHING", r.ID, r.ServerID, r.FileHash, string(data))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) UpdateReview(r Review) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	res, err := s.db.Exec("UPDATE pending_reviews SET payload=? WHERE id=?", string(data), r.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func readReview(row interface{ Scan(...any) error }) (Review, error) {
	var data []byte
	var r Review
	if err := row.Scan(&data); err != nil {
		return r, err
	}
	err := json.Unmarshal(data, &r)
	return r, err
}

func (s *Store) Review(id string) (Review, error) {
	return readReview(s.db.QueryRow("SELECT payload FROM pending_reviews WHERE id=?", id))
}

func (s *Store) PendingFile(server, hash string) (*Review, error) {
	r, err := readReview(s.db.QueryRow("SELECT payload FROM pending_reviews WHERE server_id=? AND file_hash=?", server, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

func (s *Store) Reviews() ([]Review, error) {
	rows, err := s.db.Query("SELECT payload FROM pending_reviews ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Review{}
	for rows.Next() {
		r, err := readReview(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func (s *Store) RemoveReview(id string) error {
	_, err := s.db.Exec("DELETE FROM pending_reviews WHERE id=?", id)
	return err
}

func (s *Store) FinishReview(id string, r Record) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = insertRecord(tx, r); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM pending_reviews WHERE id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}
