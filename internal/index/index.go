package index

import (
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

type Record struct {
	ServerID      string
	FileHash      string
	Path          string
	DOI           string
	PMID          string
	PMCID         string
	TitleNorm     string
	FamilyKey     string
	ItemKey       string
	AttachmentKey string
	Source        string
	IngestedAt    int64
}

type Store struct {
	db            *sql.DB
	retentionDays atomic.Int64
}

// Limit recent matches without deleting index rows. Zero allows all previous imports.
func (s *Store) SetRetentionDays(days int) { s.retentionDays.Store(int64(days)) }

func (s *Store) earliestMatch() int64 {
	days := s.retentionDays.Load()
	now := time.Now().Unix()
	if days <= 0 || days >= now/86400 {
		return 0
	}
	return now - days*86400
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS pending_reviews (
  id TEXT PRIMARY KEY, server_id TEXT NOT NULL, file_hash TEXT NOT NULL, payload TEXT NOT NULL,
  UNIQUE(server_id,file_hash)
);
CREATE TABLE IF NOT EXISTS ingest_files (
  server_id TEXT NOT NULL,
  file_hash TEXT NOT NULL,
  path TEXT,
  doi TEXT,
  pmid TEXT,
  pmcid TEXT,
  title_norm TEXT,
  item_key TEXT NOT NULL,
  attachment_key TEXT,
  source TEXT,
  ingested_at INTEGER NOT NULL,
  PRIMARY KEY (server_id, file_hash)
);
CREATE INDEX IF NOT EXISTS idx_ingest_doi ON ingest_files(server_id, doi);
CREATE INDEX IF NOT EXISTS idx_ingest_pmid ON ingest_files(server_id, pmid);
CREATE INDEX IF NOT EXISTS idx_ingest_pmcid ON ingest_files(server_id, pmcid);
CREATE INDEX IF NOT EXISTS idx_ingest_title ON ingest_files(server_id, title_norm);
CREATE INDEX IF NOT EXISTS idx_ingest_item ON ingest_files(server_id, item_key);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("ingest_files", "family_key", "TEXT"); err != nil {
		return err
	}
	if _, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_ingest_family ON ingest_files(server_id, family_key)`); err != nil {
		return err
	}
	return s.heldJobsTable()
}

func (s *Store) ensureColumn(table, col, typ string) error {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		_ = ctype
		if strings.EqualFold(name, col) {
			return nil
		}
	}
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + typ)
	return err
}

const selectCols = `server_id,file_hash,path,doi,pmid,pmcid,title_norm,IFNULL(family_key,''),item_key,attachment_key,source,ingested_at`

func (s *Store) FindByHash(serverID, hash string) (*Record, error) {
	return s.scanOne(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND file_hash=? AND ingested_at>=?`, serverID, hash, s.earliestMatch())
}

func (s *Store) FindByDOI(serverID, doi string) (*Record, error) {
	if doi == "" {
		return nil, nil
	}
	return s.scanOne(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND doi=? LIMIT 1`, serverID, doi)
}

func (s *Store) FindByPMID(serverID, pmid string) (*Record, error) {
	if pmid == "" {
		return nil, nil
	}
	return s.scanOne(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND pmid=? LIMIT 1`, serverID, pmid)
}

func (s *Store) FindByPMCID(serverID, pmcid string) (*Record, error) {
	if pmcid == "" {
		return nil, nil
	}
	return s.scanOne(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND pmcid=? LIMIT 1`, serverID, pmcid)
}

func (s *Store) FindByTitleNorm(serverID, titleNorm string) (*Record, error) {
	if titleNorm == "" {
		return nil, nil
	}
	return s.scanOne(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND title_norm=? LIMIT 1`, serverID, titleNorm)
}

func (s *Store) FindByFamilyKey(serverID, familyKey string) (*Record, error) {
	if familyKey == "" {
		return nil, nil
	}
	return s.scanOne(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND family_key=? LIMIT 1`, serverID, familyKey)
}

// RecentVerified returns recently ingested catalogue-backed rows for AI batch grounding.
func (s *Store) RecentVerified(serverID string, limit int) ([]Record, error) {
	if limit <= 0 {
		limit = 40
	}
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND ingested_at>=?
		AND (source LIKE 'crossref%' OR source LIKE 'pubmed%')
		ORDER BY ingested_at DESC LIMIT ?`, serverID, s.earliestMatch(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Record
	for rows.Next() {
		hit, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *hit)
	}
	return list, rows.Err()
}

// Match only rows with catalogue provenance. Multiple possible parents or conflicting
// identifiers require a separate item. Older filename and index-only rows are excluded.
func (s *Store) FindVerifiedParent(serverID string, candidate Record) (*Record, error) {
	if candidate.DOI == "" && candidate.PMID == "" && candidate.PMCID == "" && candidate.TitleNorm == "" && candidate.FamilyKey == "" {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM ingest_files WHERE server_id=? AND ingested_at>=?
        AND (source LIKE 'crossref%' OR source LIKE 'pubmed%')
        AND (doi=? COLLATE NOCASE OR pmid=? OR pmcid=? COLLATE NOCASE OR title_norm=? OR family_key=?)`,
		serverID, s.earliestMatch(), nullStr(candidate.DOI), nullStr(candidate.PMID), nullStr(candidate.PMCID), nullStr(candidate.TitleNorm), nullStr(candidate.FamilyKey))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var match *Record
	for rows.Next() {
		hit, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		if match != nil && match.ItemKey != hit.ItemKey {
			return nil, nil
		}
		if differentID(candidate.DOI, hit.DOI) || differentID(candidate.PMID, hit.PMID) || differentID(candidate.PMCID, hit.PMCID) {
			return nil, nil
		}
		if !familyCompatible(candidate.FamilyKey, hit) {
			continue
		}
		match = hit
	}
	return match, rows.Err()
}

// stem: keys come from filenames and rarely equal the full catalogue title.
// Accept exact family_key hits, exact title equality, or a long stem contained in the title.
func familyCompatible(familyKey string, hit *Record) bool {
	if familyKey == "" || !strings.HasPrefix(familyKey, "stem:") {
		return true
	}
	if hit.FamilyKey != "" && hit.FamilyKey == familyKey {
		return true
	}
	stem := strings.TrimPrefix(familyKey, "stem:")
	if stem == "" {
		return false
	}
	if stem == hit.TitleNorm {
		return true
	}
	title := hit.TitleNorm
	if title == "" {
		return false
	}
	return strings.Contains(title, stem) || strings.Contains(stem, title)
}

func differentID(a, b string) bool { return a != "" && b != "" && !strings.EqualFold(a, b) }

func (s *Store) Insert(r Record) error {
	return insertRecord(s.db, r)
}

func insertRecord(db interface {
	Exec(string, ...any) (sql.Result, error)
}, r Record) error {
	if r.IngestedAt == 0 {
		r.IngestedAt = time.Now().Unix()
	}
	_, err := db.Exec(`INSERT OR REPLACE INTO ingest_files
(server_id,file_hash,path,doi,pmid,pmcid,title_norm,family_key,item_key,attachment_key,source,ingested_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ServerID, r.FileHash, r.Path, nullStr(r.DOI), nullStr(r.PMID), nullStr(r.PMCID),
		nullStr(r.TitleNorm), nullStr(r.FamilyKey), r.ItemKey, r.AttachmentKey, r.Source, r.IngestedAt)
	return err
}

func (s *Store) DeleteByItemKey(serverID, itemKey string) error {
	_, err := s.db.Exec(`DELETE FROM ingest_files WHERE server_id=? AND item_key=?`, serverID, itemKey)
	return err
}

func (s *Store) scanOne(q string, args ...any) (*Record, error) {
	return scanRecord(s.db.QueryRow(q, args...))
}

func scanRecord(row interface{ Scan(...any) error }) (*Record, error) {
	var r Record
	var doi, pmid, pmcid, title, family sql.NullString
	err := row.Scan(&r.ServerID, &r.FileHash, &r.Path, &doi, &pmid, &pmcid, &title, &family,
		&r.ItemKey, &r.AttachmentKey, &r.Source, &r.IngestedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.DOI = doi.String
	r.PMID = pmid.String
	r.PMCID = pmcid.String
	r.TitleNorm = title.String
	r.FamilyKey = family.String
	return &r, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) Ping() error {
	if s == nil || s.db == nil {
		return fmt.Errorf("nil store")
	}
	return s.db.Ping()
}
