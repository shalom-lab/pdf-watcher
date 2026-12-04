package index

import "time"

// HeldJob is a watched file waiting for Zotero, AI, or a deferred retry.
type HeldJob struct {
	Path, WatchDir, CollectionID string
	Reason                       string
	RetryAfter                   int64 // unix seconds; 0 = as soon as reason clears
}

func (s *Store) UpsertHeldJob(job HeldJob) error {
	_, err := s.db.Exec(`INSERT INTO held_jobs(path,watch_dir,collection_id,reason,retry_after,updated_at)
VALUES(?,?,?,?,?,?)
ON CONFLICT(path) DO UPDATE SET
 watch_dir=excluded.watch_dir,
 collection_id=excluded.collection_id,
 reason=excluded.reason,
 retry_after=excluded.retry_after,
 updated_at=excluded.updated_at`,
		job.Path, job.WatchDir, job.CollectionID, job.Reason, job.RetryAfter, time.Now().Unix())
	return err
}

func (s *Store) DeleteHeldJob(path string) error {
	_, err := s.db.Exec(`DELETE FROM held_jobs WHERE path=?`, path)
	return err
}

func (s *Store) HeldJobs() ([]HeldJob, error) {
	rows, err := s.db.Query(`SELECT path,watch_dir,collection_id,reason,retry_after FROM held_jobs ORDER BY updated_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []HeldJob
	for rows.Next() {
		var j HeldJob
		if err := rows.Scan(&j.Path, &j.WatchDir, &j.CollectionID, &j.Reason, &j.RetryAfter); err != nil {
			return nil, err
		}
		list = append(list, j)
	}
	return list, rows.Err()
}

func (s *Store) heldJobsTable() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS held_jobs (
  path TEXT PRIMARY KEY,
  watch_dir TEXT NOT NULL,
  collection_id TEXT NOT NULL,
  reason TEXT NOT NULL,
  retry_after INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
)`)
	return err
}
