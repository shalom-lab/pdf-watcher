package pipeline

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"pdf-watcher/internal/index"
	"pdf-watcher/internal/meta"
	"pdf-watcher/internal/responses"
	"pdf-watcher/internal/zotero"
)

const (
	batchQuiet    = 45 * time.Second
	batchMaxWait  = 3 * time.Minute
	batchMaxFiles = 8
)

type prepared struct {
	Job
	ServerID string
	Hash     string
	Text     string
	Title    string
	Subject  string
}

type batchBucket struct {
	items   []prepared
	firstAt time.Time
	timer   *time.Timer
}

// batchOffer queues a prepared file into a per-folder quiet window, then runs
// the unified Identify pipeline (solo = batch of one).
func (p *Pipeline) batchOffer(item prepared) {
	key := item.WatchDir
	if key == "" {
		key = filepath.Dir(item.Path)
	}
	key = item.ServerID + "|" + key
	p.batchMu.Lock()
	defer p.batchMu.Unlock()
	b := p.batches[key]
	if b == nil {
		b = &batchBucket{firstAt: time.Now()}
		p.batches[key] = b
	}
	b.items = append(b.items, item)
	if len(b.items) >= batchMaxFiles || time.Since(b.firstAt) >= batchMaxWait {
		items := b.items
		delete(p.batches, key)
		if b.timer != nil {
			b.timer.Stop()
		}
		go p.runBatch(key, items)
		return
	}
	p.resetBatchTimer(key, b)
	p.Log.Infof(item.Path, "batch", "queued n=%d quiet=%s", len(b.items), batchQuiet)
}

func (p *Pipeline) resetBatchTimer(key string, b *batchBucket) {
	if b.timer != nil {
		b.timer.Stop()
	}
	wait := batchQuiet
	if remain := batchMaxWait - time.Since(b.firstAt); remain > 0 && remain < wait {
		wait = remain
	}
	var timer *time.Timer
	timer = time.AfterFunc(wait, func() {
		p.batchMu.Lock()
		if p.batches[key] != b || b.timer != timer {
			p.batchMu.Unlock()
			return
		}
		items := b.items
		delete(p.batches, key)
		p.batchMu.Unlock()
		p.runBatch(key, items)
	})
	b.timer = timer
}

func (p *Pipeline) runBatch(key string, items []prepared) {
	if len(items) == 0 {
		return
	}
	defer func() {
		for _, item := range items {
			p.finish(item.Job)
		}
	}()
	p.Log.Infof("-", "batch", "flush watch=%s n=%d", key, len(items))
	if err := p.identifyBatch(items); err != nil {
		delay := retryDelayFor(err)
		// Network/TLS failures usually hit every solo retry the same way; hold once and retry soon.
		if len(items) == 1 || transientNetError(err) {
			p.Log.Warn("-", "batch", fmt.Sprintf("%v; holding %d file(s) for retry in %s", err, len(items), delay))
			for _, item := range items {
				p.hold(item.Job, holdRetry, time.Now().Add(delay))
			}
			return
		}
		p.Log.Warn("-", "batch", err.Error()+"; retrying each file via Identify")
		for _, item := range items {
			if err := p.identifyBatch([]prepared{item}); err != nil {
				d := retryDelayFor(err)
				p.Log.Error(item.Path, "batch", fmt.Sprintf("%v; retry in %s", err, d))
				p.hold(item.Job, holdRetry, time.Now().Add(d))
			}
		}
	}
}

func (p *Pipeline) identifyBatch(items []prepared) error {
	cfg := p.getCfg()
	var eligible []prepared
	for _, item := range items {
		if keep, enabled := p.refreshJob(&item.Job, cfg); !enabled {
			if keep {
				p.hold(item.Job, holdRetry, time.Time{})
			}
			continue
		}
		if reason := p.waitReason(item.Job, cfg); reason != "" {
			p.hold(item.Job, reason, time.Time{})
			continue
		}
		if _, err := p.Zotero.ForServer(item.ServerID); err != nil {
			p.hold(item.Job, holdZotero, time.Time{})
			continue
		}
		hash, err := zotero.FileMD5(item.Path)
		if err != nil || hash != item.Hash {
			p.Log.Warn(item.Path, "batch", "source changed; checking again")
			p.hold(item.Job, holdRetry, time.Now().Add(stableRetryDelay))
			continue
		}
		eligible = append(eligible, item)
	}
	if len(eligible) == 0 {
		return nil
	}
	items = eligible
	profiles := cfg.AI.ActiveProfiles()
	serverID := items[0].ServerID
	knownRows, err := p.Index.RecentVerified(serverID, 40)
	if err != nil {
		return err
	}
	known := make([]meta.KnownEntry, 0, len(knownRows))
	for _, row := range knownRows {
		known = append(known, meta.KnownEntry{
			Title: row.TitleNorm, DOI: row.DOI, PMID: row.PMID, PMCID: row.PMCID,
			FamilyKey: row.FamilyKey, FileName: filepath.Base(row.Path),
		})
	}
	files := make([]meta.BatchFile, 0, len(items))
	byPath := map[string]prepared{}
	for i, item := range items {
		byPath[item.Path] = item
		f := meta.BatchFile{
			ID: fmt.Sprintf("f%d", i+1), Path: item.Path, Name: filepath.Base(item.Path),
			Text: item.Text, Title: item.Title, Subject: item.Subject,
		}
		if strings.EqualFold(filepath.Ext(item.Path), ".pdf") {
			f.PDFPath = item.Path
		}
		files = append(files, f)
	}
	resolver := meta.Resolver{
		Crossref: meta.NewCrossref(), PubMed: meta.NewPubMed(cfg.PubMed.Tool, cfg.PubMed.Email, cfg.PubMed.TimeoutSec),
		OnModelError: func(model string, err error) {
			p.Log.Warn("-", "ai", fmt.Sprintf("batch model %q: %v", model, err))
		},
	}
	for _, profile := range profiles {
		client := meta.NewOpenAI(responses.ProviderEndpoint(profile.Provider), profile.APIKey, profile.Model, profile.TimeoutSec)
		client.PDFPages = cfg.System.PDFUploadPages
		resolver.Models = append(resolver.Models, client)
	}
	results, err := resolver.Identify(files, known)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, result := range results {
		item, ok := byPath[result.Path]
		if !ok || seen[result.Path] {
			continue
		}
		seen[result.Path] = true
		rec := result.Record
		if meta.IsAIFailure(rec) {
			if result.Supplement {
				rec = meta.ReviewPlaceholder(result.Path, meta.NoMatch)
			} else {
				delay := retryDelayFor(errors.New(rec.Warn))
				p.Log.Warn(result.Path, "ai", fmt.Sprintf("%s; retry in %s", rec.Warn, delay))
				p.hold(item.Job, holdRetry, time.Now().Add(delay))
				continue
			}
		}
		r := index.Review{
			ServerID: item.ServerID, FileHash: item.Hash, Path: item.Path,
			WatchDir: item.WatchDir, CollectionID: item.CollectionID, Record: rec,
			Supplement: result.Supplement || meta.IsSupplement(result.Path),
		}
		if r.Supplement {
			r.LookupFamily = result.LookupFamily
			if r.LookupFamily == "" {
				r.LookupFamily = meta.FileFamilyKey(result.Path)
			}
		}
		if rec.Warn != "" {
			p.Log.Warn(result.Path, "meta", rec.Warn)
		}
		p.Log.Infof(result.Path, "meta", "batch role=%s group=%s source=%s title=%q doi=%s", result.Role, result.Group, rec.Source, rec.Title, rec.DOI)
		latest := p.getCfg()
		if keep, enabled := p.refreshJob(&item.Job, latest); !enabled {
			if keep {
				p.hold(item.Job, holdRetry, time.Time{})
			}
			continue
		}
		r.CollectionID = item.CollectionID
		if err := p.stageReview(r, cfg.System.AutoVerified && latest.System.AutoVerified); err != nil {
			p.Log.Error(result.Path, "review", err.Error())
			if pending, checkErr := p.Index.PendingFile(item.ServerID, item.Hash); checkErr != nil || pending == nil {
				p.hold(item.Job, holdRetry, time.Now().Add(aiRetryDelay))
			}
		}
	}
	for _, item := range items {
		if seen[item.Path] {
			continue
		}
		p.Log.Warn(item.Path, "batch", "missing from Identify results; retry later")
		p.hold(item.Job, holdRetry, time.Now().Add(aiRetryDelay))
	}
	return nil
}
